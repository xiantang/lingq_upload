package difficulty

import (
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"lingq_upload/internal/candidate"
)

// These are synthetic reading judgments for regression testing, not human ratings.
func TestPassageJudgments(t *testing.T) {
	for _, tc := range []struct {
		name, passage, wantMin, wantMax, flag, example string
	}{
		{"short", "I see a red kite.", "A1", "A2", "limited_sample", ""},
		{"dialogue", "“Wait!” “Can't you run?” “I’m tired…” “I can help.”", "A1", "A2", "short_turns_or_fragments", ""},
		{"archaic", "Whither dost thou ride? Thy horse hath no shoes.", "B2", "C1", "archaic_language", "whither"},
		{"complex", "Although the committee postponed negotiations, the representatives reluctantly acknowledged several inconsistencies which would eventually undermine the entire agreement.", "C1", "C2", "long_sentences", "although"},
		{"middle", "We wait because the next bus is late and the sky is dark.", "B1", "B2", "limited_sample", "because"},
		{"narration", "I take the small red boat to my new home.", "A2", "B1", "limited_sample", ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r, err := Estimate([]byte(tc.passage))
			if err != nil {
				t.Fatal(err)
			}
			if r.Estimate.Min != tc.wantMin || r.Estimate.Max != tc.wantMax || r.CEFR != r.Estimate ||
				r.Confidence != "low" || !slices.Contains(r.Flags, tc.flag) ||
				(tc.example != "" && !slices.Contains(r.Examples, tc.example)) {
				t.Fatalf("unexpected judgment: %+v", r)
			}
			if tc.name == "dialogue" && (r.Sentences != 4 || r.Words != 9) {
				t.Fatalf("incorrect dialogue tokenization: %+v", r)
			}
		})
	}
}

func TestSampleAndProvenance(t *testing.T) {
	for _, text := range []string{"", "?!..", "1234", "你好", "bad\x00input", "bad\xffinput"} {
		if _, err := Estimate([]byte(text)); err == nil {
			t.Errorf("accepted %q", text)
		}
	}
	const sentence = "I hear the rain on the roof of our home. "
	passage := strings.Repeat(sentence, 200)
	r, err := Estimate([]byte(passage))
	if err != nil || r.Words != 2000 || r.Sentences != 200 || r.Confidence != "moderate" || len(r.TextSHA256) != 64 {
		t.Fatalf("unexpected full sample: %+v, %v", r, err)
	}
	again, err := Estimate([]byte(passage))
	if err != nil || !reflect.DeepEqual(r, again) {
		t.Fatal("estimate changed on identical bytes")
	}
	changed, err := Estimate([]byte(passage + "Thou shalt not pass."))
	if err != nil || changed.TextSHA256 == r.TextSHA256 || changed.ArchaicWords != 0 || changed.Words != 2000 {
		t.Fatal("digest should cover all text while the word counts use only the sample")
	}
}

func TestOverride(t *testing.T) {
	r, err := Estimate([]byte("We sit on a hill."))
	if err != nil {
		t.Fatal(err)
	}
	// Midnight in Singapore is still the previous day in UTC.
	now := time.Date(2026, 1, 1, 16, 0, 0, 0, time.UTC)
	o := Override{TextSHA256: r.TextSHA256, Min: "B1", Max: "B2", Reviewer: "Fixture", ReviewedOn: "2026-01-02", Reason: "Subject vocabulary appears later."}
	for _, edit := range []func(*Override){
		func(x *Override) { x.Min = "C1" },
		func(x *Override) { x.Min = "XX" },
		func(x *Override) { x.Max = "C3" },
		func(x *Override) { x.Reviewer = " " },
		func(x *Override) { x.Reason = "" },
		func(x *Override) { x.ReviewedOn = "2026-01-03" },
		func(x *Override) { x.ReviewedOn = "2026-13-01" },
		func(x *Override) { x.TextSHA256 = strings.Repeat("0", 64) },
	} {
		bad := o
		edit(&bad)
		if err := r.Apply(bad, now); err == nil || r.Override != nil || r.CEFR != r.Estimate {
			t.Fatal("invalid decision applied")
		}
	}
	original := r.Estimate
	if err := r.Apply(o, now); err != nil {
		t.Fatal(err)
	}
	if r.Override == nil || *r.Override != o || r.Estimate != original || r.CEFR != (candidate.CEFRRange{Min: "B1", Max: "B2"}) {
		t.Fatal("override did not retain both judgments")
	}
}
