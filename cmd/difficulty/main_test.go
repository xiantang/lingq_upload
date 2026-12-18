package main

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"lingq_upload/internal/candidate"
	"lingq_upload/internal/difficulty"
)

func writeInput(t *testing.T, name, contents string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), name)
	if err := os.WriteFile(path, []byte(contents), 0600); err != nil {
		t.Fatal(err)
	}
	return path
}

func TestDifficultyCLI(t *testing.T) {
	now := time.Date(2026, 2, 1, 0, 0, 0, 0, time.UTC)
	const original = `{"title":"A Walk","custom":{"id":9007199254740993},"candidate":{"version":1,"id":"walk","visibility":"private","edition":{"language":"en-GB"},"catalog":{"status":"unknown"}}}`
	text := writeInput(t, "passage.txt", "We set out on foot.\n")
	draft := writeInput(t, "draft.json", original)
	invoke := func(args ...string) []byte {
		t.Helper()
		var out bytes.Buffer
		if err := run(args, &out, now); err != nil {
			t.Fatal(err)
		}
		return out.Bytes()
	}
	var baseline difficulty.Report
	if err := json.Unmarshal(invoke("-text", text), &baseline); err != nil || baseline.Estimate.Min != "A1" {
		t.Fatalf("bad estimate: %v", err)
	}
	estimated := invoke("-text", text, "-draft", draft)
	doc, err := candidate.Parse(estimated)
	if err != nil || doc.Candidate == nil || doc.Candidate.CEFR == nil || *doc.Candidate.CEFR != baseline.Estimate || !bytes.Contains(estimated, []byte("9007199254740993")) {
		t.Fatalf("missing provider extension or reading level: %v", err)
	}
	o := difficulty.Override{TextSHA256: baseline.TextSHA256, Min: "A2", Max: "B1", ReviewedOn: "2026-01-31", Reviewer: "Fixture", Reason: "Later sections include idioms."}
	raw, err := json.Marshal(o)
	if err != nil {
		t.Fatal(err)
	}
	review := writeInput(t, "override.json", string(raw))
	previous := writeInput(t, "estimated.json", string(estimated))
	final := invoke("-text", text, "-override", review, "-draft", previous)
	doc, err = candidate.Parse(final)
	if err != nil || doc.Candidate == nil || doc.Candidate.CEFR == nil || doc.Candidate.CEFR.Min != "A2" || doc.Candidate.Visibility != "private" || candidate.Evaluate(*doc.Candidate, now).Eligible {
		t.Fatalf("reviewed document invalid or changed visibility or permissions: %v", err)
	}
	var result struct {
		Difficulty difficulty.Report `json:"difficulty"`
	}
	if err := json.Unmarshal(final, &result); err != nil || result.Difficulty.Override == nil || *result.Difficulty.Override != o ||
		result.Difficulty.Estimate != baseline.Estimate || result.Difficulty.CEFR != *doc.Candidate.CEFR {
		t.Fatal("override record lost")
	}
	if data, err := os.ReadFile(draft); err != nil || string(data) != original {
		t.Fatal("input was changed")
	}

	// A valid new review is insufficient if the existing decision cannot be
	// tied to this same passage. Re-running without a review must also fail.
	reviewed := writeInput(t, "reviewed.json", string(final))
	invoke("-text", text, "-draft", reviewed, "-override", review)
	prior := bytes.LastIndex(final, []byte(baseline.TextSHA256))
	if prior <= bytes.Index(final, []byte(baseline.TextSHA256)) {
		t.Fatal("reviewed draft lacks both assessment and override digests")
	}
	for name, input := range map[string]string{
		"different passage": strings.Replace(string(estimated), baseline.TextSHA256, strings.Repeat("0", 64), 1),
		"malformed digest":  strings.Replace(string(estimated), baseline.TextSHA256, "short", 1),
		"missing digest":    strings.Replace(string(estimated), "text_sha256", "other", 1),
		"wrong type":        strings.Replace(string(estimated), `"`+baseline.TextSHA256+`"`, "123", 1),
		"range alone":       strings.Replace(original, `"version":1`, `"version":1,"cefr":{"min":"A2","max":"B1"}`, 1),
		"prior review":      string(final[:prior]) + strings.Repeat("0", 64) + string(final[prior+64:]),
	} {
		t.Run(name, func(t *testing.T) {
			if _, err := candidate.Parse([]byte(input)); err != nil {
				t.Fatal(err)
			}
			path := writeInput(t, "assessed.json", input)
			var out bytes.Buffer
			if err := run([]string{"-text", text, "-draft", path, "-override", review}, &out, now); err == nil || out.Len() != 0 {
				t.Fatal("replaced an assessment without a matching digest")
			}
		})
	}

	other := writeInput(t, "other.txt", "A different text.")
	nonEnglish := writeInput(t, "foreign.json", strings.Replace(original, "en-GB", "es", 1))
	legacy := writeInput(t, "legacy.json", `{"title":"Sample"}`)
	for _, args := range [][]string{nil, {"-text", text, "extra"}, {"-text", text, "-draft", previous}, {"-text", text, "-draft", nonEnglish},
		{"-text", text, "-draft", reviewed}, {"-text", text, "-draft", legacy}, {"-text", other, "-override", review}, {"-text", text, "-override", legacy}} {
		var out bytes.Buffer
		if err := run(args, &out, now); err == nil || out.Len() != 0 {
			t.Fatal("invalid input produced a result")
		}
	}
}

func TestInvalidOverrideJSON(t *testing.T) {
	const fields = `"text_sha256":"abc","reviewer":"me","reviewed_on":"2026-01-02","reason":"test","min":"A1","max":"A2"`
	for _, raw := range []string{"", "[]", "{}", "{" + fields + `,"max":"B1"}`, "{" + fields + `,"Max":"B1"}`,
		"{" + fields + `,"unknown":"field"}`, "{" + fields + "} null"} {
		if _, err := parseOverride([]byte(raw)); err == nil {
			t.Errorf("accepted %s", raw)
		}
	}
}
