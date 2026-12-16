// Package review verifies a private audiobook proposal and records human
// decisions. Nothing in this package connects to LingQ or publishes content.
package review

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"

	"lingq_upload/internal/candidate"
	"lingq_upload/internal/storage"
)

// Report is for the private CLI. Never send it to a dashboard endpoint.
type Report struct {
	AccountID    int64              `json:"account_id"`
	Document     candidate.Document `json:"metadata"`
	Rights       candidate.Decision `json:"rights"`
	Fingerprints map[string]string  `json:"observed_sha256"`
	Blockers     []string           `json:"blockers"`
	Revision     string             `json:"revision"`
	LastEvent    int64              `json:"last_event"`
	Status       string             `json:"approval_status"`
	Confirmation string             `json:"confirmation,omitempty"`
	snapshot     json.RawMessage
}

// Inspect reads the metadata and verifies the declared local files before
// consulting the latest decision. Check again at the point of any future use.
func Inspect(ctx context.Context, db *storage.Store, accountID int64, file string, now time.Time) (Report, error) {
	if accountID <= 0 {
		return Report{}, errors.New("a positive account is required")
	}
	files := make(fileSet)
	var metadata bytes.Buffer
	root := filepath.Dir(file)
	if !files.track(root, true) || !files.read(file, &metadata) {
		return Report{}, errors.New("cannot read candidate metadata")
	}
	data := metadata.Bytes()
	doc, err := candidate.Parse(data)
	if err != nil {
		return Report{}, err
	}
	if doc.Candidate == nil {
		return Report{}, errors.New("a legacy book has no candidate record")
	}
	c := doc.Candidate
	r := Report{
		AccountID: accountID, Document: doc, Rights: candidate.Evaluate(*c, now),
		Fingerprints: make(map[string]string), Blockers: []string{}, Status: "missing",
	}
	r.Blockers = append(r.Blockers, r.Rights.Reasons...)
	if c.Visibility != "shared" {
		r.Blockers = append(r.Blockers, "Shared visibility was not requested")
	}
	if c.Work == nil || c.Work.Title == "" || c.Edition == nil || c.Edition.Title == "" ||
		c.Recording == nil || c.Recording.Title == "" {
		r.Blockers = append(r.Blockers, "Identify the work, edition and recording")
	}
	cat := c.Catalog
	date, err := time.Parse(time.DateOnly, cat.CheckedOn)
	if cat.Status != "clear" || len(cat.Matches) != 0 || strings.TrimSpace(cat.Query) == "" ||
		strings.TrimSpace(cat.Notes) == "" || strings.TrimSpace(cat.Reviewer) == "" ||
		err != nil || date.Year() == 0 || cat.CheckedOn > now.In(time.FixedZone("SGT", 8*3600)).Format(time.DateOnly) {
		r.Blockers = append(r.Blockers, "A documented, clear LingQ catalog comparison is required")
	}
	for _, a := range c.Assets {
		if a.Exclusion != "" {
			continue
		}
		actual, ok := files.fingerprint(root, a)
		if !ok {
			r.Blockers = append(r.Blockers, a.Kind+" file missing, empty, unsafe or unreadable")
			continue
		}
		r.Fingerprints[a.Kind] = actual
		if actual != a.SHA256 {
			r.Blockers = append(r.Blockers, a.Kind+" file changed")
		}
	}
	// Retain human-readable evidence, but only a digest of unmodeled legacy
	// fields. Bind the review to every byte, including fields added later.
	r.snapshot, err = json.Marshal(struct {
		Account  int64              `json:"account_id"`
		Metadata candidate.Document `json:"metadata"`
		Digest   string             `json:"metadata_sha256"`
	}{accountID, doc, digest(data)})
	if err != nil {
		return Report{}, err
	}
	r.Revision = digest(r.snapshot)
	history, err := db.ApprovalHistory(ctx, accountID, c.ID)
	if err != nil {
		return Report{}, err
	}
	// A track or the metadata can change while we read later tracks or the ledger.
	if !files.unchanged() {
		r.Blockers = append(r.Blockers, "Candidate files changed during inspection")
	}
	if len(history) != 0 {
		last := history[0]
		r.LastEvent = last.ID
		switch {
		case last.Decision == "revoke":
			r.Status = "revoked"
		case last.Revision != r.Revision || len(r.Blockers) != 0:
			r.Status = "stale"
		case last.Decision == "approve":
			r.Status = "approved"
		}
	}
	if len(r.Blockers) == 0 && r.Status != "approved" {
		// Bind confirmation to the previous decision too. An earlier preview
		// cannot replay an approval after a revocation of the same edition.
		r.Confirmation = digest([]byte(fmt.Sprintf("%s/%d", r.Revision, r.LastEvent)))
	}
	return r, nil
}

func digest(b []byte) string {
	return fmt.Sprintf("%x", sha256.Sum256(b))
}

// fileSet keeps the first observed identity for every file and track directory.
// Rechecking open descriptors alone misses atomic replacement of a pathname.
type fileSet map[string]os.FileInfo

func sameState(before, after os.FileInfo) bool {
	return os.SameFile(before, after) && (before.IsDir() ||
		(before.Size() == after.Size() && before.ModTime().Equal(after.ModTime())))
}

func (files fileSet) track(path string, directory bool) bool {
	info, err := os.Lstat(path)
	if err != nil || info.IsDir() != directory {
		return false
	}
	if !directory && (!info.Mode().IsRegular() || info.Size() == 0) {
		return false
	}
	if first, ok := files[path]; ok {
		return sameState(first, info)
	}
	files[path] = info
	return true
}

func (files fileSet) read(path string, dst io.Writer) bool {
	if !files.track(path, false) {
		return false
	}
	f, err := os.Open(path)
	if err != nil {
		return false
	}
	n, readErr := io.Copy(dst, f)
	after, statErr := f.Stat()
	closeErr := f.Close()
	return readErr == nil && statErr == nil && closeErr == nil &&
		n == files[path].Size() && sameState(files[path], after)
}

func (files fileSet) unchanged() bool {
	for path, first := range files {
		now, err := os.Lstat(path)
		if err != nil || now.Mode()&os.ModeSymlink != 0 || !sameState(first, now) {
			return false
		}
	}
	return true
}

// For multiple tracks the hash covers their ordered, fixed-size binary
// SHA-256 digests. Swapping two tracks invalidates the recording.
func (files fileSet) fingerprint(root string, asset candidate.Asset) (string, bool) {
	paths := asset.Paths
	if len(paths) == 0 {
		paths = []string{asset.Path}
	}
	total := sha256.New()
	for _, relative := range paths {
		if !candidate.IsAssetPath(relative) {
			return "", false
		}
		path := root
		parts := strings.Split(relative, "/")
		for _, part := range parts[:len(parts)-1] {
			path = filepath.Join(path, part)
			if !files.track(path, true) {
				return "", false
			}
		}
		h := sha256.New()
		if !files.read(filepath.Join(root, relative), h) {
			return "", false
		}
		if len(paths) == 1 {
			return fmt.Sprintf("%x", h.Sum(nil)), true
		}
		total.Write(h.Sum(nil))
	}
	return fmt.Sprintf("%x", total.Sum(nil)), true
}

// Approve repeats inspection and requires the confirmation from that exact
// preview and approval history. The caller supplies a human reviewer's reason.
func Approve(ctx context.Context, db *storage.Store, accountID int64, file, confirmation, reviewer, reason string, now time.Time) error {
	r, err := Inspect(ctx, db, accountID, file, now)
	if err != nil {
		return err
	}
	if r.Confirmation == "" || r.Confirmation != confirmation {
		return errors.New("blocked, already approved or stale confirmation, inspect the candidate again")
	}
	return db.RecordApproval(ctx, storage.Approval{
		AccountID: accountID, CandidateID: r.Document.Candidate.ID, Revision: r.Revision,
		Decision: "approve", Reviewer: reviewer, Reason: reason, Snapshot: r.snapshot,
	}, r.LastEvent)
}

// Revoke targets one existing approval even after the local files are lost.
func Revoke(ctx context.Context, db *storage.Store, accountID int64, id string, event int64, reviewer, reason string) error {
	history, err := db.ApprovalHistory(ctx, accountID, id)
	if err != nil {
		return err
	}
	if len(history) == 0 || history[0].Decision != "approve" || history[0].ID != event {
		return errors.New("no matching active approval, check the history")
	}
	a := history[0]
	a.Decision, a.Reviewer, a.Reason = "revoke", reviewer, reason
	return db.RecordApproval(ctx, a, event)
}

// CheckShared returns an error unless this exact proposal still has a current
// human approval. It does not enable or perform any network operation.
func CheckShared(ctx context.Context, db *storage.Store, accountID int64, file string, now time.Time) error {
	r, err := Inspect(ctx, db, accountID, file, now)
	if err != nil {
		return err
	}
	if r.Status != "approved" || len(r.Blockers) != 0 {
		return fmt.Errorf("Shared review blocked (%s), inspect the candidate", r.Status)
	}
	return nil
}
