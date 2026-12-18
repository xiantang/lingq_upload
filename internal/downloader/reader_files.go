package downloader

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"html"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"lingq_upload/internal/discovery"
)

const (
	readerPageLimit  = 2 << 20
	readerEPUBLimit  = 64 << 20
	readerTrackLimit = 256 << 20
	readerAudioLimit = 900 << 20
	readerCoverLimit = 16 << 20
	readerCueLimit   = 1 << 20
)

var (
	readerFormat = regexp.MustCompile(`(?i)(?:downloadFileByFormat\(\s*["']|data-value\s*=\s*["'])(epub|mp3zip|mp3|cue)["']`)
	readerLevel  = regexp.MustCompile(`(?i)<a\b[^>]*\bhref=["']/level/[^"']+["'][^>]*>\s*([^<]+)</a>`)
	readerCover  = regexp.MustCompile(`(?i)<meta\b[^>]*\bproperty=["']og:image["'][^>]*\bcontent=["']([^"']+)["']`)
)

// FetchReaderFiles prepares one catalog entry in a new, empty private directory.
// It emits book.epub, numbered MP3s and optionally 001.cue, cover.jpg/cover.png
// and level.json. The caller owns staging, full EPUB validation and conversion.
func FetchReaderFiles(ctx context.Context, bookURL, dir string) error {
	return fetchReaderFiles(ctx, bookURL, dir, nil)
}

func fetchReaderFiles(ctx context.Context, bookURL, dir string, transport http.RoundTripper) error {
	if !discovery.IsEnglishEReaderBookURL(bookURL) {
		return errors.New("invalid English e-Reader book URL")
	}
	info, err := os.Lstat(filepath.Clean(dir))
	if dir == "" || err != nil || !info.IsDir() {
		return errors.New("invalid reader staging directory")
	}
	files, err := os.ReadDir(dir)
	if err != nil || len(files) != 0 {
		return errors.New("reader staging directory must be empty")
	}
	tmp, err := os.MkdirTemp(dir, ".reader-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(tmp)

	client := &http.Client{
		Transport: transport,
		Timeout:   5 * time.Minute,
		CheckRedirect: func(r *http.Request, via []*http.Request) error {
			if len(via) >= 5 || !readerOrigin(r.URL) {
				return errors.New("invalid reader redirect")
			}
			return nil
		},
	}
	if err := downloadReaderFiles(ctx, client, bookURL, tmp); err != nil {
		return err
	}
	files, err = os.ReadDir(tmp)
	if err != nil {
		return err
	}
	for _, file := range files {
		if err := ctx.Err(); err != nil {
			return err
		}
		// Unlike Rename, Link cannot replace an existing destination.
		if err := os.Link(filepath.Join(tmp, file.Name()), filepath.Join(dir, file.Name())); err != nil {
			return err
		}
	}
	return nil
}

func readerOrigin(u *url.URL) bool {
	return u.User == nil && u.Scheme == "https" && u.Host == "english-e-reader.net"
}

func readerGET(ctx context.Context, client *http.Client, target string, limit int64) (io.ReadCloser, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, target, nil)
	if err != nil || !readerOrigin(req.URL) {
		return nil, errors.New("invalid reader request")
	}
	resp, err := client.Do(req)
	if err != nil {
		// Transport errors can include private redirect links.
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		return nil, errors.New("reader request failed")
	}
	if resp.StatusCode != http.StatusOK {
		resp.Body.Close()
		return nil, &httpStatusError{status: resp.StatusCode}
	}
	if resp.ContentLength > limit {
		resp.Body.Close()
		return nil, errors.New("reader response too large")
	}
	return resp.Body, nil
}

func downloadReaderFiles(ctx context.Context, client *http.Client, bookURL, dir string) error {
	body, err := readerGET(ctx, client, bookURL, readerPageLimit)
	if err != nil {
		return err
	}
	data, err := io.ReadAll(io.LimitReader(body, readerPageLimit+1))
	body.Close()
	if err != nil || len(data) > readerPageLimit {
		return errors.New("invalid reader page")
	}
	page := html.UnescapeString(string(data))
	slug := strings.TrimPrefix(bookURL, englishEReaderBaseURL+"/book/")
	download := englishEReaderBaseURL + "/download?link=" + slug + "&format="
	formats := make(map[string]bool)
	for _, m := range readerFormat.FindAllStringSubmatch(page, -1) {
		formats[strings.ToLower(m[1])] = true
	}
	available := func(format string) bool {
		return formats[format] || strings.Contains(page, "download?link="+slug+"&format="+format)
	}
	if !available("epub") || (!available("mp3zip") && !available("mp3")) {
		return errors.New("reader requires an EPUB and audio")
	}
	get := func(target, name string, limit int64) error {
		body, err := readerGET(ctx, client, target, limit)
		if err != nil {
			return err
		}
		defer body.Close()
		return saveReaderFile(dir, name, body, limit)
	}
	if err := get(download+"epub", "book.epub", readerEPUBLimit); err != nil {
		return fmt.Errorf("download EPUB: %w", err)
	}
	if available("mp3zip") {
		if err := get(download+"mp3zip", "tracks.zip", readerAudioLimit); err != nil {
			return fmt.Errorf("download audio archive: %w", err)
		}
		archive := filepath.Join(dir, "tracks.zip")
		if err := extractReaderTracks(ctx, archive, dir); err != nil {
			return fmt.Errorf("read audio archive: %w", err)
		}
		if err := os.Remove(archive); err != nil {
			return err
		}
	} else {
		if err := get(download+"mp3", "001.mp3", readerTrackLimit); err != nil {
			return fmt.Errorf("download audio: %w", err)
		}
		if available("cue") {
			if err := get(download+"cue", "001.cue", readerCueLimit); err != nil {
				return fmt.Errorf("download CUE: %w", err)
			}
		}
	}
	// Lowercase level links from the navigation menu precede the actual
	// book label. Check each link for the provider's full level spelling.
	for _, m := range readerLevel.FindAllStringSubmatch(page, -1) {
		if level := findFirstLevel(m[1]); level != "" {
			b, err := json.Marshal(map[string]string{"level": mapEnglishLevel(level)})
			if err != nil {
				return err
			}
			if err := os.WriteFile(filepath.Join(dir, "level.json"), b, 0600); err != nil {
				return err
			}
			break
		}
	}
	if m := readerCover.FindStringSubmatch(page); m != nil {
		u, err := url.Parse(m[1])
		if err == nil && readerOrigin(u) && strings.HasPrefix(u.Path, "/covers/") &&
			!strings.ContainsAny(strings.TrimPrefix(u.Path, "/covers/"), "/\\") {
			ext := strings.ToLower(filepath.Ext(u.Path))
			if ext == ".jpeg" {
				ext = ".jpg"
			}
			if ext == ".jpg" || ext == ".png" {
				var status *httpStatusError
				if err := get(u.String(), "cover"+ext, readerCoverLimit); err != nil &&
					!(errors.As(err, &status) && status.status == http.StatusNotFound) {
					return fmt.Errorf("download cover: %w", err)
				}
			}
		}
	}
	return nil
}

// Only caller-generated filenames are used, including for ZIP members.
func saveReaderFile(dir, name string, src io.Reader, limit int64) error {
	in := bufio.NewReader(io.LimitReader(src, limit+1))
	header, err := in.Peek(12)
	if err != nil && !errors.Is(err, io.EOF) {
		return err
	}
	var valid bool
	switch filepath.Ext(name) {
	case ".epub", ".zip":
		valid = strings.HasPrefix(string(header), "PK\x03\x04")
	case ".mp3":
		valid = strings.HasPrefix(string(header), "ID3") ||
			(len(header) >= 4 && header[0] == 0xff && header[1]&0xe0 == 0xe0)
	case ".png", ".jpg":
		mime := http.DetectContentType(header)
		valid = (mime == "image/png" && name == "cover.png") || (mime == "image/jpeg" && name == "cover.jpg")
	case ".cue":
		data, err := io.ReadAll(in)
		if err != nil || int64(len(data)) > limit || strings.ContainsRune(string(data), 0) {
			return errors.New("invalid CUE data")
		}
		cue := strings.ReplaceAll(strings.TrimPrefix(string(data), "\ufeff"), "\r\n", "\n")
		lines := strings.Split(strings.ReplaceAll(cue, "\r", "\n"), "\n")
		for i, line := range lines {
			// A cue sheet must only refer to the local, renamed track.
			fields := strings.Fields(line)
			if len(fields) == 0 {
				continue
			}
			switch strings.ToUpper(fields[0]) {
			case "CDTEXTFILE":
				return errors.New("external CUE reference")
			case "FILE":
				if valid {
					return errors.New("multiple audio files in CUE")
				}
				lines[i] = `FILE "001.mp3" MP3`
				valid = true
			}
		}
		in = bufio.NewReader(strings.NewReader(strings.Join(lines, "\n")))
	}
	if !valid {
		return fmt.Errorf("invalid %s response", filepath.Ext(name))
	}
	out, err := os.OpenFile(filepath.Join(dir, name), os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
	if err != nil {
		return err
	}
	n, err := io.Copy(out, in)
	closeErr := out.Close()
	if err != nil {
		return err
	}
	if n > limit {
		return errors.New("reader file too large")
	}
	return closeErr
}
