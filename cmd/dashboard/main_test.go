package main

import (
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestPeerAccess(t *testing.T) {
	const server = "100.80.1.2"
	const peer = "100.81.2.3"
	const host = server + ":8765"
	local := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Host != "127.0.0.1" {
			t.Error("unvalidated host")
		}
		w.WriteHeader(http.StatusOK)
	})
	h, err := peerHandler(server, peer, 8765, local)
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		client, host, site string
		want               int
	}{
		{peer, host, "none", 200},
		{server, host, "same-origin", 200},
		{"100.84.3.2", host, "none", 403},
		{"192.168.5.1", host, "none", 403},
		{peer, "example.org", "none", 403},
		{peer, host, "cross-site", 403},
	} {
		r := httptest.NewRequest("GET", "http://"+tc.host+"/api/overview", nil)
		r.RemoteAddr = tc.client + ":10000"
		r.Header.Set("X-Forwarded-For", peer)
		r.Header.Set("Sec-Fetch-Site", tc.site)
		w := httptest.NewRecorder()
		protected(h).ServeHTTP(w, r)
		if w.Code != tc.want {
			t.Errorf("%+v: got %d", tc, w.Code)
		}
	}
	for _, ip := range []string{"", "0.0.0.0", "::", "127.0.0.1", server} {
		if _, err := peerHandler(server, ip, 8765, local); err == nil {
			t.Errorf("accepted peer %q", ip)
		}
	}
}
