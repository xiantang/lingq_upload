package main

import (
	"bufio"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"time"
)

// measure writes only the report date and elapsed seconds. Never count the
// generation time of a scheduled report as human review time.
func measure(path string, input io.Reader, prompt, out io.Writer, clock func() time.Time) error {
	invalid := errors.New("expected an existing weekly JSON report")
	info, err := os.Lstat(path)
	if err != nil || !info.Mode().IsRegular() {
		return invalid
	}
	f, err := os.Open(path)
	if err != nil {
		return invalid
	}
	defer f.Close()
	current, err := f.Stat()
	if err != nil || !os.SameFile(info, current) {
		return invalid
	}
	var header struct {
		End        time.Time  `json:"window_end"`
		Eligible   []struct{} `json:"eligible"`
		Unresolved []struct{} `json:"unresolved"`
		Graded     []struct{} `json:"graded"`
		Failures   []struct{} `json:"failed_jobs"`
	}
	dec := json.NewDecoder(f)
	if dec.Decode(&header) != nil || dec.Decode(new(any)) != io.EOF || header.End.IsZero() ||
		header.Eligible == nil || header.Unresolved == nil || header.Failures == nil {
		return invalid
	}
	day := header.End.Format(time.DateOnly)
	lines := bufio.NewScanner(input)
	fmt.Fprintf(prompt, "Report %s has %d eligible, %d unresolved, %d graded titles and %d failures. Press Enter to begin.\n",
		day, len(header.Eligible), len(header.Unresolved), len(header.Graded), len(header.Failures))
	if !lines.Scan() {
		return errors.New("review cancelled")
	}
	start := clock()
	fmt.Fprintln(prompt, "Press Enter when the review is complete. Use Ctrl+C to discard an interrupted session.")
	if !lines.Scan() {
		return errors.New("review cancelled")
	}
	elapsed := clock().Sub(start)
	if elapsed < time.Second {
		return errors.New("review session too short")
	}
	_, err = fmt.Fprintf(out, "%s,%.1f\n", day, elapsed.Seconds())
	return err
}
