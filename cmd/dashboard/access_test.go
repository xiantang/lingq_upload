package main

import (
	"bytes"
	"context"
	"fmt"
	"log"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"lingq_upload/internal/storage"
)

const (
	loopback = "127.0.0.1"
	serverIP = "100.80.1.2"
	laptopIP = "100.81.2.3"
	phoneIP  = "100.83.4.5"
)

func dashboardRequest(method, host, client, target string) *http.Request {
	r := httptest.NewRequest(method, target, nil)
	r.Host = host + ":8765"
	r.RemoteAddr = client + ":1234"
	return r
}

func checkResponse(t *testing.T, h http.Handler, r *http.Request, want int) *httptest.ResponseRecorder {
	t.Helper()
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	if w.Code != want {
		t.Fatalf("%s %s returned %d, want %d", r.Method, r.URL.Path, w.Code, want)
	}
	if w.Header().Get("Cache-Control") != "no-store" || len(w.Header().Values("Set-Cookie")) != 0 {
		t.Fatal("expected uncached response without session cookies")
	}
	return w
}

func TestListenerTrust(t *testing.T) {
	local, err := endpointsFor(8765, "", "", nil)
	if err != nil || len(local) != 1 || local[loopback] == nil {
		t.Fatal("expected only a loopback listener by default")
	}
	for _, pair := range [][2]string{{"", laptopIP}, {serverIP, ""}, {"0.0.0.0", laptopIP}} {
		if _, err := endpointsFor(8765, pair[0], pair[1], nil); err == nil {
			t.Fatal("accepted unsafe listener configuration")
		}
	}
	before, err := endpointsFor(8765, serverIP, laptopIP, nil)
	if err != nil {
		t.Fatal(err)
	}
	const replacement = "100.82.3.4"
	after, err := endpointsFor(8765, serverIP, replacement, nil)
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		h            http.Handler
		host, client string
	}{
		{before[serverIP], serverIP, laptopIP},
		{after[serverIP], serverIP, replacement},
		{local[loopback], "localhost", loopback},
	} {
		r := dashboardRequest("GET", tc.host, tc.client, "/assets/dashboard.js")
		r.Header.Set("Origin", "http://"+r.Host)
		r.Header.Set("Sec-Fetch-Site", "same-origin")
		checkResponse(t, tc.h, r, 200)
	}

	for _, target := range []string{"/", "/uploads", "/api/overview", "/assets/dashboard.js",
		"/files/book.epub", "/analytics.sqlite", "/assets/%2e%2e/templates/dashboard.html"} {
		for _, method := range []string{"GET", "HEAD"} {
			for _, ip := range []string{loopback, serverIP} {
				r := dashboardRequest(method, ip, laptopIP, target)
				r.Header.Set("Cookie", "session=expired")
				r.Header.Set("X-Forwarded-For", replacement)
				r.Header.Set("Forwarded", "for="+loopback)
				checkResponse(t, after[ip], r, 403)
			}
		}
	}
	for _, host := range []string{"example.org:8765", "localhost:9000", "127.0.0.1"} {
		r := dashboardRequest("GET", loopback, loopback, "/")
		r.Host = host
		checkResponse(t, local[loopback], r, 403)
	}
}

func TestDashboardDevices(t *testing.T) {
	db, err := storage.Open(context.Background(), filepath.Join(t.TempDir(), "devices.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	both, err := endpointsFor(8765, serverIP, laptopIP+","+phoneIP, db)
	if err != nil {
		t.Fatal(err)
	}
	revoked, err := endpointsFor(8765, serverIP, laptopIP, db)
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name    string
		handler http.Handler
		client  string
		want    int
	}{
		{"laptop", both[serverIP], laptopIP, 200},
		{"phone", both[serverIP], phoneIP, 200},
		{"unlisted", both[serverIP], phoneIP + "0", 403},
		{"revoked phone", revoked[serverIP], phoneIP, 403},
		{"remaining laptop", revoked[serverIP], laptopIP, 200},
	} {
		t.Run(tc.name, func(t *testing.T) {
			for _, target := range []string{"/", "/discovery", "/discovery/weekly", "/api/overview", "/assets/dashboard.js"} {
				r := dashboardRequest("GET", serverIP, tc.client, target)
				r.Header.Set("X-Forwarded-For", laptopIP)
				r.Header.Set("Forwarded", "for="+laptopIP)
				if target == "/" {
					r.Header.Set("Sec-Fetch-Site", "cross-site")
					r.Header.Set("Sec-Fetch-Mode", "navigate")
					r.Header.Set("Sec-Fetch-Dest", "document")
				}
				checkResponse(t, tc.handler, r, tc.want)
			}
		})
	}
	checkResponse(t, both[serverIP], dashboardRequest("GET", "localhost", phoneIP, "/"), 403)
}

func TestRejectInvalidPeerLists(t *testing.T) {
	for _, peers := range []string{
		"," + laptopIP, laptopIP + ",", laptopIP + ",," + phoneIP, laptopIP + ", " + phoneIP,
		laptopIP + "," + laptopIP, laptopIP + "," + serverIP, laptopIP + ",100.64.0.0/10",
		laptopIP + ",192.168.1.1", laptopIP + ",*", "invalid," + laptopIP,
	} {
		if _, err := endpointsFor(8765, serverIP, peers, nil); err == nil {
			t.Errorf("accepted invalid peer list %q", peers)
		}
	}
}

func TestBrowserBoundary(t *testing.T) {
	endpoints, err := endpointsFor(8765, serverIP, laptopIP, nil)
	if err != nil {
		t.Fatal(err)
	}
	for host, client := range map[string]string{loopback: loopback, serverIP: laptopIP} {
		for _, target := range []string{"/api/overview", "/assets/dashboard.js"} {
			r := dashboardRequest("GET", host, client, target)
			r.Header.Set("Sec-Fetch-Mode", "navigate")
			r.Header.Set("Sec-Fetch-Dest", "document")
			r.Header.Set("Sec-Fetch-Site", "cross-site")
			checkResponse(t, endpoints[host], r, 403)
		}
		for _, tc := range []struct {
			method, site, origin string
			want                 int
		}{
			{"GET", "cross-site", "", 403},
			{"HEAD", "same-site", "", 403},
			{"GET", "", "null", 403},
			{"GET", "", "http://" + host + ":9999", 403},
			{"POST", "", "https://example.org", 403},
			{"POST", "cross-site", "", 403},
			{"POST", "", "", 405},
			{"PUT", "same-origin", "", 405},
			{"DELETE", "", "", 405},
			{"OPTIONS", "", "", 405},
		} {
			r := dashboardRequest(tc.method, host, client, "/api/overview")
			r.Header.Set("Sec-Fetch-Mode", "navigate")
			if tc.site != "" {
				r.Header.Set("Sec-Fetch-Site", tc.site)
			}
			if tc.origin != "" {
				r.Header.Set("Origin", tc.origin)
			}
			checkResponse(t, endpoints[host], r, tc.want)
		}
	}
}

func TestDashboardRedaction(t *testing.T) {
	const marker = "synthetic-private-key-4391"
	t.Setenv("APIKey", "Token "+marker)
	var logs bytes.Buffer
	defer log.SetOutput(log.Writer())
	log.SetOutput(&logs)
	log.New(serverLog{}, "", 0).Print("panic: ", marker)

	ctx := context.Background()
	file := filepath.Join(t.TempDir(), marker+".sqlite")
	if _, err := storage.Open(ctx, file); err != nil {
		t.Fatal(err)
	}
	db, err := storage.OpenReadOnly(ctx, file)
	if err != nil {
		t.Fatal(err)
	}
	endpoints, err := endpointsFor(8765, serverIP, laptopIP, db)
	if err != nil {
		t.Fatal(err)
	}
	check := func(target string, want int) {
		t.Helper()
		r := dashboardRequest("GET", serverIP, laptopIP, target)
		r.Header.Set("Authorization", "Token "+marker)
		w := checkResponse(t, endpoints[serverIP], r, want)
		if strings.Contains(w.Body.String(), marker) || strings.Contains(fmt.Sprint(w.Header()), marker) {
			t.Errorf("credential reflected in browser response (status %d)", want)
		}
	}
	for _, target := range []string{"/", "/courses", "/uploads", "/discovery", "/discovery/weekly", "/api/overview", "/api/courses",
		"/assets/dashboard.js", "/assets/htmx.min.js", "/assets/dashboard.css", "/assets/book.svg"} {
		check(target, 200)
	}
	for _, target := range []string{"/assets/%2e%2e/templates/dashboard.html", "/assets/", "/.env",
		"/files/book.epub", "/analytics.sqlite", "/dashboard.log"} {
		check(target, 404)
	}
	check("/assets/index.html?APIKey="+marker, 404)
	check("/api/overview?APIKey="+marker, 400)
	check("/courses?APIKey="+marker, 400)
	for _, dest := range []string{"document", "iframe"} {
		r := dashboardRequest("GET", serverIP, laptopIP, "/reports")
		r.Header.Set("Sec-Fetch-Site", "cross-site")
		r.Header.Set("Sec-Fetch-Mode", "navigate")
		r.Header.Set("Sec-Fetch-Dest", dest)
		if dest == "document" {
			checkResponse(t, endpoints[serverIP], r, 200)
		} else {
			checkResponse(t, endpoints[serverIP], r, 403)
		}
	}
	if err := os.Remove(file); err != nil {
		t.Fatal(err)
	}
	check("/api/overview", 500)
	check("/", 500)
	if logs.Len() == 0 || strings.Contains(logs.String(), marker) {
		t.Fatal("expected redacted HTTP diagnostics")
	}
}
