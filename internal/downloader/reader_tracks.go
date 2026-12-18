package downloader

import (
	"archive/zip"
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path"
	"regexp"
	"strconv"
	"strings"
	"unicode"
)

const maxReaderTracks = 256

var trackDigits = regexp.MustCompile(`[0-9]+`)

// The ZIP reader parses all directory headers before the caller can inspect
// the member count. Bound that work separately from streaming the tracks.
type readerArchive struct {
	io.ReaderAt
	ctx       context.Context
	remaining int64
}

func (r *readerArchive) ReadAt(buf []byte, off int64) (int, error) {
	if err := r.ctx.Err(); err != nil {
		return 0, err
	}
	r.remaining -= int64(len(buf))
	if r.remaining < 0 {
		return 0, errors.New("audio archive read limit exceeded")
	}
	return r.ReaderAt.ReadAt(buf, off)
}

// extractReaderTracks accepts flat archives or one enclosing directory. No
// archive names are used as paths, and sidecars other than a single-file CUE
// are ignored, even if they have names reserved for generated metadata.
func extractReaderTracks(ctx context.Context, archive, dir string) error {
	file, err := os.Open(archive)
	if err != nil {
		return err
	}
	defer file.Close()
	info, err := file.Stat()
	if err != nil {
		return err
	}
	r := &readerArchive{ReaderAt: file, ctx: ctx, remaining: 1 << 20}
	z, err := zip.NewReader(r, info.Size())
	if err != nil {
		return err
	}
	if len(z.File) > 1024 {
		return errors.New("too many audio archive members")
	}
	r.remaining = readerAudioLimit
	var tracks []*zip.File
	var cues []*zip.File
	var parent string
	var total uint64
	seen := make(map[string]bool)
	for _, f := range z.File {
		name := strings.TrimSuffix(f.Name, "/")
		key := strings.ToLower(name)
		if name == "." || len(name) > 512 || !fs.ValidPath(name) || strings.ContainsAny(name, "\\:") ||
			strings.IndexFunc(name, unicode.IsControl) >= 0 || seen[key] || f.Flags&1 != 0 ||
			(!f.Mode().IsRegular() && !f.Mode().IsDir()) || f.Mode()&fs.ModeSymlink != 0 {
			return errors.New("unsafe audio archive member")
		}
		seen[key] = true
		if f.UncompressedSize64 > readerTrackLimit || total+f.UncompressedSize64 > readerAudioLimit {
			return errors.New("audio archive too large")
		}
		total += f.UncompressedSize64
		if f.Mode().IsDir() || strings.HasPrefix(name, "__MACOSX/") || strings.HasPrefix(path.Base(name), "._") {
			continue
		}
		switch path.Ext(key) {
		case ".cue":
			cues = append(cues, f)
		case ".mp3":
			if len(tracks) == 0 {
				parent = path.Dir(name)
			}
			if path.Dir(name) != parent || strings.Contains(parent, "/") || len(tracks) >= maxReaderTracks {
				return errors.New("unsupported audio archive layout")
			}
			tracks = append(tracks, f)
		}
	}
	if len(tracks) == 0 {
		return errors.New("empty audio archive")
	}
	// Check the original sequence before renaming to the lexically ordered
	// names expected by the uploader. Otherwise renaming can hide a gap.
	if len(tracks) > 1 {
		ordered := make([]*zip.File, len(tracks))
		for _, f := range tracks {
			stem := strings.TrimSuffix(path.Base(f.Name), path.Ext(f.Name))
			numbers := trackDigits.FindAllString(stem, 2)
			if len(numbers) != 1 {
				return errors.New("ambiguous audio track number")
			}
			number, err := strconv.Atoi(numbers[0])
			if err != nil || number < 1 || number > len(tracks) || ordered[number-1] != nil {
				return errors.New("invalid audio track sequence")
			}
			ordered[number-1] = f
		}
		tracks = ordered
	}
	extract := func(f *zip.File, name string, limit int64) error {
		if err := ctx.Err(); err != nil {
			return err
		}
		in, err := f.Open()
		if err != nil {
			return err
		}
		defer in.Close()
		return saveReaderFile(dir, name, in, limit)
	}
	for i, f := range tracks {
		if err := extract(f, fmt.Sprintf("%03d.mp3", i+1), readerTrackLimit); err != nil {
			return err
		}
	}
	if len(tracks) == 1 && len(cues) == 1 {
		return extract(cues[0], "001.cue", readerCueLimit)
	}
	return nil
}
