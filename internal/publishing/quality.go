package publishing

import (
	"bufio"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
)

// ErrAudioGap indicates that a selected recording is on the owner's quality hold list.
var ErrAudioGap = errors.New("recording has a known audio gap")

var errAudioCheck = errors.New("could not verify recording quality")

// CheckAudio compares only the selected book's upload tracks with the owner's
// optional list. Call this on selection or confirmation, never for every row.
func (s *Service) CheckAudio(ctx context.Context, bookID string) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	dir, err := ResolveBook(s.root, bookID)
	if err != nil {
		return errInvalidBook
	}
	return s.checkTracks(ctx, dir, bookID)
}

func (s *Service) checkTracks(ctx context.Context, dir, bookID string) error {
	blocked, err := audioHolds(filepath.Join(s.runtime, "blocked-audio.sha256"))
	if err != nil || len(blocked) == 0 {
		return err
	}
	// Follow upload_book.py's split-first preference. An original unsplit
	// recording may remain in the parent directory after splitting.
	split := filepath.Join(dir, filepath.Base(dir)+"_splitted")
	for _, folder := range []string{split, dir} {
		files, err := os.ReadDir(folder)
		if folder == split && os.IsNotExist(err) {
			continue
		}
		if err != nil {
			return errAudioCheck
		}
		selected := false
		for _, entry := range files {
			if !strings.HasSuffix(entry.Name(), ".mp3") || strings.HasPrefix(entry.Name(), ".") {
				continue
			}
			selected = true
			digest, err := trackDigest(ctx, filepath.Join(folder, entry.Name()))
			if err != nil {
				return err
			}
			if blocked[digest] {
				return ErrAudioGap
			}
		}
		if selected {
			now, err := inspectBook(dir, false)
			if err != nil || now.ID != bookID {
				return errInvalidBook
			}
			return ctx.Err()
		}
	}
	return errInvalidBook
}

func audioHolds(path string) (map[string]bool, error) {
	info, err := os.Lstat(path)
	if os.IsNotExist(err) {
		return nil, nil
	}
	if err != nil || !info.Mode().IsRegular() {
		return nil, errAudioCheck
	}
	f, err := os.Open(path)
	if err != nil {
		return nil, errAudioCheck
	}
	defer f.Close()
	hashes := make(map[string]bool)
	lines := bufio.NewScanner(f)
	for lines.Scan() {
		line := lines.Text()
		if len(line) != sha256.Size*2 || strings.ToLower(line) != line {
			return nil, errAudioCheck
		}
		if _, err := hex.DecodeString(line); err != nil {
			return nil, errAudioCheck
		}
		hashes[line] = true
	}
	if lines.Err() != nil {
		return nil, errAudioCheck
	}
	return hashes, nil
}

func trackDigest(ctx context.Context, path string) (string, error) {
	info, err := os.Lstat(path)
	if err != nil || !info.Mode().IsRegular() || info.Size() <= 0 || info.Size() > maxTrack {
		return "", errAudioCheck
	}
	f, err := os.Open(path)
	if err != nil {
		return "", errAudioCheck
	}
	defer f.Close()
	sum := sha256.New()
	for remaining := info.Size(); remaining > 0; {
		if err := ctx.Err(); err != nil {
			return "", err
		}
		n, err := io.CopyN(sum, f, min(remaining, 1<<20))
		if err != nil {
			return "", errAudioCheck
		}
		remaining -= n
	}
	after, err := f.Stat()
	if err != nil || !os.SameFile(info, after) || info.Size() != after.Size() || !info.ModTime().Equal(after.ModTime()) {
		return "", errAudioCheck
	}
	return hex.EncodeToString(sum.Sum(nil)), nil
}
