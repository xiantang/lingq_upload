package main

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"lingq_upload/internal/discovery"
)

func TestArchiveCLI(t *testing.T) {
	t.Setenv("APIKey", "Token synthetic")
	db := filepath.Join(t.TempDir(), "discovery.sqlite")
	now := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	ctx := context.Background()
	const catalog = `{"books":[
		{"id":1,"title":"Sample One","language":"English","url_iarchive":"https://archive.org/details/first"},
		{"id":2,"title":"Sample Two","language":"English","url_iarchive":"https://archive.org/details/second"}
	]}`
	const summary = "https://be-api.us.archive.org/views/v1/short/"
	calls := 0
	client := &http.Client{Transport: transport(func(r *http.Request) (*http.Response, error) {
		if r.Method != http.MethodGet || r.Header.Get("Authorization") != "" {
			t.Fatal("unexpected method or credentials")
		}
		if r.URL.Host == "librivox.org" {
			return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(catalog))}, nil
		}
		calls++
		status, body := 200, `{"first":{"have_data":true,"last_30day":12}}`
		switch r.URL.String() {
		case summary + "first":
			if calls > 1 {
				body = `{"first":{"have_data":true,"last_30day":0}}`
			}
		case summary + "second":
			status, body = 429, "private error body"
		default:
			t.Fatalf("unexpected request %s", r.URL)
		}
		return &http.Response{StatusCode: status, Body: io.NopCloser(strings.NewReader(body))}, nil
	})}
	invoke := func(args ...string) []discovery.Entry {
		t.Helper()
		var out bytes.Buffer
		if err := run(ctx, append(args, "-db", db), &out, client, now); err != nil {
			t.Fatal(err)
		}
		if args[0] == "archive" {
			var summary map[string]int
			if json.Unmarshal(out.Bytes(), &summary) != nil || len(summary) != 1 || summary["processed"] != 1 {
				t.Fatal("expected just the processed count on stdout")
			}
			return nil
		}
		var rows []discovery.Entry
		if err := json.Unmarshal(out.Bytes(), &rows); err != nil {
			t.Fatal(err)
		}
		return rows
	}
	const id = "librivox:1"
	original := invoke("librivox", "-title", "Sample")
	now = now.Add(time.Hour)
	for _, flags := range [][]string{nil, {"-id", id, "-all"}, {"-id", "librivox:99"}} {
		var out bytes.Buffer
		args := append([]string{"archive", "-db", db}, flags...)
		if err := run(ctx, args, &out, client, now); err == nil || out.Len() != 0 || calls != 0 {
			t.Fatalf("expected rejection before lookup for %v", flags)
		}
	}

	invoke("archive", "-id", id)
	now = now.Add(time.Hour)
	invoke("archive", "-id", id)
	history := invoke("history", "-id", id)
	current := invoke("list")
	if len(original) != 2 || len(history) != 3 || len(current) != 2 ||
		!reflect.DeepEqual(history[2], original[0]) || !history[0].RetrievedAt.Equal(now) ||
		!reflect.DeepEqual(current, []discovery.Entry{history[0], original[1]}) {
		t.Fatal("unexpected Archive refresh history or latest recordings")
	}
	for i, want := range []int64{0, 12} {
		m := history[i].Document.Candidate.Popularity
		if len(m) != 3 || m[0].Value == nil || *m[0].Value != want || history[i].CatalogRetrievedAt == nil ||
			!history[i].CatalogRetrievedAt.Equal(original[0].RetrievedAt) {
			t.Fatal("refresh lost a count or the original LibriVox retrieval time")
		}
	}

	now = now.Add(time.Hour)
	var out bytes.Buffer
	err := run(ctx, []string{"archive", "-db", db, "-all"}, &out, client, now)
	if err == nil || !strings.Contains(err.Error(), "429") || strings.Contains(err.Error(), "private") ||
		out.Len() != 0 || calls != 4 {
		t.Fatalf("expected clean failure on the second item, got %v after %d lookups", err, calls)
	}
	if !reflect.DeepEqual(invoke("history", "-id", id), history) || !reflect.DeepEqual(invoke("list"), current) {
		t.Fatal("rate-limited batch committed a partial update")
	}
}
