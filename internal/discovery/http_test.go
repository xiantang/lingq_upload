package discovery

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/cookiejar"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
)

func TestFetchPublicCatalogOnly(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "" || r.Header.Get("Cookie") != "" || r.Header.Get("User-Agent") == "" {
			t.Error("unexpected catalog headers")
		}
		switch r.URL.Path {
		case "/public":
			w.WriteHeader(http.StatusTooManyRequests)
			_, _ = io.WriteString(w, "slow down")
		case "/redirect":
			http.Redirect(w, r, "/private", http.StatusFound)
		case "/large":
			_, _ = io.CopyN(w, strings.NewReader(strings.Repeat("x", maxResponseSize+1)), maxResponseSize+1)
		default:
			t.Error("unexpected network request")
		}
	}))
	defer server.Close()
	client := server.Client()
	client.Jar, _ = cookiejar.New(nil)
	u, err := url.Parse(server.URL)
	if err != nil {
		t.Fatal(err)
	}
	client.Jar.SetCookies(u, []*http.Cookie{{Name: "private", Value: "secret"}})
	ctx := context.Background()
	data, status, err := fetch(ctx, client, server.URL+"/public")
	if err != nil || status != 429 || string(data) != "slow down" {
		t.Fatalf("status %d: %v", status, err)
	}
	for _, path := range []string{"/large", "/redirect"} {
		if data, _, err := fetch(ctx, client, server.URL+path); err == nil || data != nil {
			t.Fatalf("unexpected data from %s", path)
		}
	}
	if client.CheckRedirect != nil || len(client.Jar.Cookies(u)) != 1 {
		t.Fatal("changed caller's HTTP settings")
	}
	cancelled, cancel := context.WithCancel(ctx)
	cancel()
	if _, _, err := fetch(cancelled, client, server.URL+"/private"); !errors.Is(err, context.Canceled) {
		t.Fatalf("expected cancellation, got %v", err)
	}
}
