// Command difficulty estimates an English passage offline and can emit a
// private candidate draft with the assessment attached.
package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"strings"
	"time"
	"unicode/utf8"

	"lingq_upload/internal/candidate"
	"lingq_upload/internal/difficulty"
)

func main() {
	if err := run(os.Args[1:], os.Stdout, time.Now()); err != nil && !errors.Is(err, flag.ErrHelp) {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}

func run(args []string, out io.Writer, now time.Time) error {
	flags := flag.NewFlagSet("difficulty", flag.ContinueOnError)
	text := flags.String("text", "", "English plain text file (UTF-8)")
	draft := flags.String("draft", "", "emit a copy of this candidate with the assessment")
	override := flags.String("override", "", "JSON review bound to the input text SHA-256")
	if err := flags.Parse(args); err != nil {
		return err
	}
	if *text == "" || flags.NArg() != 0 {
		return errors.New("usage: difficulty -text passage.txt [-draft pair.json] [-override review.json]")
	}
	data, err := read(*text)
	if err != nil {
		return err
	}
	report, err := difficulty.Estimate(data)
	if err != nil {
		return err
	}
	if *override != "" {
		raw, err := read(*override)
		if err != nil {
			return err
		}
		review, err := parseOverride(raw)
		if err != nil {
			return err
		}
		if err := report.Apply(review, now); err != nil {
			return err
		}
	}
	enc := json.NewEncoder(out)
	enc.SetIndent("", "  ")
	if *draft == "" {
		return enc.Encode(report)
	}
	raw, err := read(*draft)
	if err != nil {
		return err
	}
	return emitDraft(enc, raw, report)
}

func read(path string) ([]byte, error) {
	const maxBytes = 32 << 20
	f, err := os.Open(path)
	if err != nil {
		return nil, errors.New("cannot open difficulty input")
	}
	defer f.Close()
	st, err := f.Stat()
	if err != nil || !st.Mode().IsRegular() || st.Size() < 1 || st.Size() > maxBytes {
		return nil, errors.New("expected a nonempty regular file up to 32 MiB")
	}
	b, err := io.ReadAll(io.LimitReader(f, maxBytes+1))
	if err != nil || int64(len(b)) != st.Size() {
		return nil, errors.New("incomplete difficulty input")
	}
	return b, nil
}

// Reject repeated, misspelled and case-folded fields in a manual decision.
func parseOverride(raw []byte) (difficulty.Override, error) {
	bad := errors.New("invalid difficulty override JSON")
	var o difficulty.Override
	if !utf8.Valid(raw) || !json.Valid(raw) {
		return o, bad
	}
	fields := map[string]*string{
		"text_sha256": &o.TextSHA256, "min": &o.Min, "max": &o.Max,
		"reviewer": &o.Reviewer, "reviewed_on": &o.ReviewedOn, "reason": &o.Reason,
	}
	dec := json.NewDecoder(bytes.NewReader(raw))
	if tok, err := dec.Token(); err != nil || tok != json.Delim('{') {
		return o, bad
	}
	for dec.More() {
		tok, err := dec.Token()
		key, ok := tok.(string)
		if err != nil || !ok || fields[key] == nil || dec.Decode(fields[key]) != nil {
			return o, bad
		}
		delete(fields, key)
	}
	if len(fields) > 0 {
		return o, bad
	}
	return o, nil
}

func emitDraft(enc *json.Encoder, raw []byte, report difficulty.Report) error {
	doc, err := candidate.Parse(raw)
	if err != nil || doc.Candidate == nil {
		return errors.New("expected a valid candidate draft")
	}
	c := doc.Candidate
	if c.Edition != nil && c.Edition.Language != "" && c.Edition.Language != "en" && !strings.HasPrefix(c.Edition.Language, "en-") {
		return errors.New("expected an English edition")
	}
	// Typed candidate metadata intentionally drops unrelated provider fields.
	// Preserve those fields and any exact JSON numbers in the draft copy.
	var draft, fields map[string]json.RawMessage
	if json.Unmarshal(raw, &draft) != nil || json.Unmarshal(draft["candidate"], &fields) != nil {
		return errors.New("invalid candidate draft")
	}
	if previous, assessed := draft["difficulty"]; assessed || c.CEFR != nil {
		if report.Override == nil {
			return errors.New("draft already has a difficulty decision, supply a reviewed override or start with an unassessed draft")
		}
		// Apply checked the new review against the passage. Also bind that
		// passage to the existing assessment before replacing any decision.
		var assessment map[string]json.RawMessage
		var digest string
		if json.Unmarshal(previous, &assessment) != nil ||
			json.Unmarshal(assessment["text_sha256"], &digest) != nil || digest != report.TextSHA256 {
			return errors.New("draft requires a matching difficulty.text_sha256 or a fresh unassessed draft")
		}
		if prior, ok := assessment["override"]; ok {
			review, err := parseOverride(prior)
			if err != nil || review.TextSHA256 != digest {
				return errors.New("draft contains an invalid or mismatched prior override")
			}
		}
	}
	fields["cefr"], err = json.Marshal(report.CEFR)
	if err != nil {
		return err
	}
	draft["candidate"], err = json.Marshal(fields)
	if err != nil {
		return err
	}
	draft["difficulty"], err = json.Marshal(report)
	if err != nil {
		return err
	}
	return enc.Encode(draft)
}
