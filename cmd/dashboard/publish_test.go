package main

import (
	"context"
	"io"
	"net/http"
	"net/url"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"

	"lingq_upload/internal/publishing"
	"lingq_upload/internal/storage"
)

// Exercise the real Tailscale Host rewrite and same-origin form checks without
// listening on any interface, loading a key or permitting a remote operation.
func TestPublishingPeer(t *testing.T) {
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "catalog.sqlite")
	db, err := storage.Open(ctx, path)
	if err != nil {
		t.Fatal(err)
	}
	if err := db.Import(ctx, storage.Batch{AccountID: 42, CatalogLanguage: "en", RunID: "sync", ObservedAt: time.Now(), Status: "complete"}); err != nil {
		t.Fatal(err)
	}
	worker, err := publishing.New(db, path, t.TempDir(), t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	endpoints, err := endpointsWithPublisher(8765, serverIP, laptopIP+","+phoneIP, db, worker)
	if err != nil {
		t.Fatal(err)
	}
	handler := endpoints[serverIP]
	target := "/publish/upload"
	get := dashboardRequest("GET", serverIP, phoneIP, "/publish")
	w := checkResponse(t, handler, get, 200)
	token := regexp.MustCompile(`(?s)action="/publish/upload".*?name="token" value="([a-f0-9]{64})"`).FindStringSubmatch(w.Body.String())
	if len(token) != 2 || w.Header().Get("Referrer-Policy") != "same-origin" {
		t.Fatal("missing form token or invalid referrer policy")
	}
	origin := "http://" + serverIP + ":8765"
	for _, tc := range []struct {
		peer, origin string
		status       int
	}{
		{phoneIP, "", 403}, {phoneIP, "null", 403}, {phoneIP, "http://other.example", 403}, {laptopIP, origin, 403},
	} {
		r := dashboardRequest("POST", serverIP, tc.peer, target)
		r.Header.Set("Origin", tc.origin)
		r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		r.Body = io.NopCloser(strings.NewReader(url.Values{"token": {token[1]}}.Encode()))
		checkResponse(t, handler, r, tc.status)
	}
	// Fresh grant, correct Origin. The missing confirmation must stop the write.
	w = checkResponse(t, handler, dashboardRequest("GET", serverIP, phoneIP, "/publish"), 200)
	token = regexp.MustCompile(`(?s)action="/publish/upload".*?name="token" value="([a-f0-9]{64})"`).FindStringSubmatch(w.Body.String())
	r := dashboardRequest("POST", serverIP, phoneIP, target)
	r.Header.Set("Origin", origin)
	r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	r.Body = io.NopCloser(strings.NewReader("token=" + token[1]))
	checkResponse(t, handler, r, http.StatusBadRequest)
	if worker.Latest(42).State != "" {
		t.Fatal("unconfirmed job started")
	}
}
