package downloader

import (
	"context"
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"time"

	"lingq_upload/internal/discovery"
)

// FetchStorybookFiles stages the current story.html and the original full
// English narration as 001.mp3 in an empty directory for private preparation.
func FetchStorybookFiles(ctx context.Context, bookURL, expectedTitle, expectedAuthor string, info discovery.StorybookMetadata, dir string) error {
	return fetchStorybookFiles(ctx, bookURL, expectedTitle, expectedAuthor, info, dir, nil)
}

func fetchStorybookFiles(ctx context.Context, bookURL, title, author string, info discovery.StorybookMetadata,
	dir string, transport http.RoundTripper) error {
	stat, err := os.Lstat(filepath.Clean(dir))
	if dir == "" || err != nil || !stat.IsDir() {
		return errors.New("invalid story staging directory")
	}
	entries, err := os.ReadDir(dir)
	if err != nil || len(entries) != 0 {
		return errors.New("story staging directory must be empty")
	}
	// Both URLs are canonical and served directly. A redirect, even on the
	// same host, could silently switch to a different edition or recording.
	client := &http.Client{
		Timeout: 2 * time.Minute, Transport: transport,
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}
	page, err := discovery.VerifiedStorybookPage(ctx, client, bookURL, title, author, info)
	if err != nil {
		return err
	}
	// Only after verification is AudioURL known to be the current full-track
	// source on storybookscanada.ca for the selected English story ID.
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, info.AudioURL, nil)
	if err != nil {
		return errors.New("invalid story narration URL")
	}
	resp, err := client.Do(req)
	if err != nil {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		return errors.New("could not fetch story narration")
	}
	defer resp.Body.Close()
	const limit = 64 << 20
	if resp.StatusCode != http.StatusOK || resp.ContentLength > limit {
		return errors.New("unavailable or oversized story narration")
	}
	tmp, err := os.MkdirTemp(dir, ".story-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(tmp)
	if err := saveReaderFile(tmp, "001.mp3", resp.Body, limit); err != nil {
		return err
	}
	if err := os.WriteFile(filepath.Join(tmp, "story.html"), page, 0600); err != nil {
		return err
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	audio := filepath.Join(dir, "001.mp3")
	if err := os.Link(filepath.Join(tmp, "001.mp3"), audio); err != nil {
		return err
	}
	if err := os.Link(filepath.Join(tmp, "story.html"), filepath.Join(dir, "story.html")); err != nil {
		return errors.Join(err, os.Remove(audio))
	}
	return nil
}
