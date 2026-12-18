// Package publishing stages books for explicit dashboard uploads.
package publishing

import (
	"archive/zip"
	"bytes"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"mime"
	"mime/multipart"
	"net/url"
	"os"
	"path"
	"path/filepath"
	"strings"
	"unicode"
	"unicode/utf8"
)

const (
	maxBookSize = 1 << 30
	maxTracks   = 256
	maxMetadata = 1 << 20
	maxEPUB     = 64 << 20
	maxCover    = 16 << 20
	maxTrack    = 256 << 20
)

var errInvalidBook = errors.New("invalid or unavailable book")

// ErrStorybookFolder directs manual uploads to the source-bound preparation flow.
var ErrStorybookFolder = errors.New("use discovery to prepare Storybooks Canada")

// Book is a prepared upload choice. An ID is not a path or an authorization.
type Book struct {
	ID, Title string
	Tracks    int
}

func mediaRoot(root string) (string, error) {
	if strings.TrimSpace(root) == "" {
		return "", errInvalidBook
	}
	abs, err := filepath.Abs(root)
	if err != nil || strings.ContainsAny(abs, "*?[") || abs == "/" {
		return "", errInvalidBook
	}
	info, err := os.Lstat(abs)
	if err != nil || !info.IsDir() {
		return "", errInvalidBook
	}
	// Resolve system aliases such as /var on macOS before checking descendants.
	resolved, err := filepath.EvalSymlinks(abs)
	if err != nil || strings.ContainsAny(resolved, "*?[") {
		return "", errInvalidBook
	}
	return resolved, nil
}

func plainName(name string) bool {
	return name != "" && len(name) <= 255 && name[0] != '.' && utf8.ValidString(name) &&
		strings.IndexFunc(name, unicode.IsControl) < 0 && strings.TrimSpace(name) == name &&
		!strings.ContainsAny(name, "/\\:*?[\"")
}

// Books lists prepared directories without parsing or decompressing the EPUBs.
func Books(root string) ([]Book, error) {
	var books []Book
	err := scanBooks(root, func(_ string, b Book) bool {
		books = append(books, b)
		return false
	})
	return books, err
}

// ResolveBook rechecks a selection immediately before invoking the uploader.
// Use only the server's paths, never a filename or path supplied by a form.
func ResolveBook(root, id string) (string, error) {
	if len(id) != sha256.Size*2 {
		return "", errInvalidBook
	}
	var selected string
	err := scanBooks(root, func(dir string, b Book) bool {
		if b.ID != id {
			return false
		}
		selected = dir
		return true
	})
	if err != nil || selected == "" {
		return "", errInvalidBook
	}
	b, err := inspectBook(selected, true)
	if err != nil || b.ID != id {
		return "", errInvalidBook
	}
	return selected, nil
}

func scanBooks(root string, visit func(string, Book) bool) error {
	root, err := mediaRoot(root)
	if err != nil {
		return err
	}
	dirs, err := os.ReadDir(root)
	if err != nil {
		return err
	}
	for _, d := range dirs {
		if !d.IsDir() || !plainName(d.Name()) {
			continue
		}
		dir := filepath.Join(root, d.Name())
		if b, err := inspectBook(dir, false); err == nil && visit(dir, b) {
			break
		}
	}
	return nil
}

func fileLimit(name string) int64 {
	switch name {
	case "metadata.json":
		return maxMetadata
	case "cover.png", "cover.jpg", "cover.jpeg":
		return maxCover
	}
	switch filepath.Ext(name) {
	case ".epub":
		return maxEPUB
	case ".mp3":
		return maxTrack
	}
	return 0
}

func inspectBook(dir string, validate bool) (Book, error) {
	var book Book
	var epubFile string
	var used int64
	var splitTracks int
	// Reject a stale choice after changes to the prepared media. Full content
	// hashes are recorded separately by upload_history at upload time.
	key := sha256.New()
	fmt.Fprintln(key, filepath.Base(dir))
	subdir := filepath.Base(dir) + "_splitted"
	for _, folder := range []string{"", subdir} {
		base := filepath.Join(dir, folder)
		stat, err := os.Lstat(base)
		if folder != "" && os.IsNotExist(err) {
			continue
		}
		if err != nil || !stat.IsDir() {
			return Book{}, errInvalidBook
		}
		files, err := os.ReadDir(base)
		if err != nil {
			return Book{}, errInvalidBook
		}
		for _, entry := range files {
			name := entry.Name()
			if entry.Type()&os.ModeSymlink != 0 {
				return Book{}, errInvalidBook
			}
			limit := fileLimit(name)
			if limit == 0 || strings.HasPrefix(name, ".") {
				continue // ignore .DS_Store, old .cue/.zip archives, etc.
			}
			info, err := entry.Info()
			if err != nil || !plainName(name) || !info.Mode().IsRegular() || info.Size() <= 0 || info.Size() > limit {
				return Book{}, errInvalidBook
			}
			used += info.Size()
			if used > maxBookSize {
				return Book{}, errInvalidBook
			}
			filename := filepath.Join(base, name)
			fmt.Fprintf(key, "%s/%s\x00%d %d\n", folder, name, info.Size(), info.ModTime().UnixNano())
			switch {
			case name == "metadata.json" && folder == "":
				data, err := os.ReadFile(filename)
				if err != nil || len(data) > maxMetadata || !utf8.Valid(data) {
					return Book{}, errInvalidBook
				}
				// Match the uploader's case-sensitive JSON keys. A struct
				// would also accept "TITLE" and could show a different book.
				var meta map[string]json.RawMessage
				if json.Unmarshal(data, &meta) != nil || json.Unmarshal(meta["title"], &book.Title) != nil ||
					strings.TrimSpace(book.Title) == "" || strings.IndexFunc(book.Title, unicode.IsControl) >= 0 ||
					utf8.RuneCountInString(book.Title) > 512 {
					return Book{}, errInvalidBook
				}
				// Storybooks history and duplicate checks rely on a canonical
				// folder. Only the discovery worker stages it before renaming.
				var source, ref string
				if json.Unmarshal(meta["source"], &source) == nil && strings.EqualFold(strings.TrimSpace(source), "Storybooks Canada") &&
					!strings.HasPrefix(filepath.Base(dir), ".incoming-") {
					provider, url := readerSource(filepath.Base(dir))
					if provider != "storybookscanada" || json.Unmarshal(meta["sourceURL"], &ref) != nil || url != ref {
						return Book{}, ErrStorybookFolder
					}
				}
				var tags []string
				if raw, ok := meta["tags"]; ok && json.Unmarshal(raw, &tags) != nil {
					return Book{}, errInvalidBook
				}
				key.Write(data)
			case filepath.Ext(name) == ".epub" && folder == "":
				if epubFile != "" {
					return Book{}, errInvalidBook
				}
				epubFile = filename
			case filepath.Ext(name) == ".mp3":
				if folder == "" {
					book.Tracks++
				} else {
					splitTracks++
				}
			}
		}
	}
	// Match upload_book.py's preference for the downloader's split tracks.
	if splitTracks > 0 {
		book.Tracks = splitTracks
	}
	if book.Title == "" || book.Tracks < 1 || book.Tracks > maxTracks || epubFile == "" ||
		(validate && !validEPUB(epubFile)) {
		return Book{}, errInvalidBook
	}
	book.ID = hex.EncodeToString(key.Sum(nil))
	return book, nil
}

// ReceiveBook stages flat browser files and makes them visible only after
// validation. The HTTP handler must cap the body before creating the reader.
func ReceiveBook(root string, reader *multipart.Reader) (Book, error) {
	root, err := mediaRoot(root)
	if err != nil || reader == nil {
		return Book{}, errInvalidBook
	}
	tmp, err := os.MkdirTemp(root, ".browser-")
	if err != nil {
		return Book{}, errInvalidBook
	}
	defer os.RemoveAll(tmp)
	names := make(map[string]bool)
	var cover, epub bool
	remaining := int64(maxBookSize)
	for {
		part, err := reader.NextRawPart()
		if err == io.EOF {
			break
		}
		if err != nil || len(names) >= maxTracks+3 || len(part.Header.Values("Content-Disposition")) != 1 {
			return Book{}, errInvalidBook
		}
		// Part.FileName silently strips path components. Reject them instead.
		kind, params, err := mime.ParseMediaType(part.Header.Get("Content-Disposition"))
		name := params["filename"]
		limit := fileLimit(name)
		if err != nil || kind != "form-data" || params["name"] != "files" ||
			!plainName(name) || names[strings.ToLower(name)] || limit == 0 || part.Header.Get("Content-Transfer-Encoding") != "" {
			return Book{}, errInvalidBook
		}
		switch filepath.Ext(name) {
		case ".jpg", ".jpeg", ".png":
			if cover {
				return Book{}, errInvalidBook
			}
			cover = true
		case ".epub":
			if epub {
				return Book{}, errInvalidBook
			}
			epub = true
		}
		names[strings.ToLower(name)] = true
		out, err := os.OpenFile(filepath.Join(tmp, name), os.O_CREATE|os.O_WRONLY|os.O_EXCL, 0600)
		if err != nil {
			return Book{}, errInvalidBook
		}
		limit = min(limit, remaining)
		n, err := io.Copy(out, io.LimitReader(part, limit+1))
		closeErr := out.Close()
		if err != nil || closeErr != nil || n == 0 || n > limit {
			return Book{}, errInvalidBook
		}
		remaining -= n
	}
	if _, err := inspectBook(tmp, true); err != nil {
		return Book{}, err
	}
	var random [12]byte
	if _, err := rand.Read(random[:]); err != nil {
		return Book{}, errInvalidBook
	}
	dir := filepath.Join(root, "upload-"+hex.EncodeToString(random[:]))
	if err := os.Rename(tmp, dir); err != nil {
		return Book{}, errInvalidBook
	}
	book, err := inspectBook(dir, false)
	if err != nil {
		os.RemoveAll(dir)
	}
	return book, err
}

// validEPUB verifies the container and every resource the Python reader may
// load. Do not extract files. Check both declared and actual expanded sizes.
func validEPUB(filename string) bool {
	z, err := zip.OpenReader(filename)
	if err != nil {
		return false
	}
	defer z.Close()
	if len(z.File) > 4096 {
		return false
	}
	members := make(map[string]*zip.File)
	var expanded uint64
	for _, f := range z.File {
		name := strings.TrimSuffix(f.Name, "/")
		if name == "." || !fs.ValidPath(name) || strings.ContainsAny(name, "\\:\x00") ||
			f.Flags&1 != 0 || f.UncompressedSize64 > 32<<20 {
			return false
		}
		if f.FileInfo().IsDir() {
			continue
		}
		expanded += f.UncompressedSize64
		if !f.Mode().IsRegular() || members[name] != nil || expanded > 256<<20 {
			return false
		}
		members[name] = f
	}
	// Archive links and OPF manifest aliases must not multiply the expansion
	// budget. Validate the actual bytes (including CRC) before handing off.
	var pkg string
	for name, f := range members {
		stream, err := f.Open()
		if err != nil {
			return false
		}
		dest := io.Discard
		var data bytes.Buffer
		if name == "mimetype" || name == "META-INF/container.xml" {
			if f.UncompressedSize64 > maxMetadata {
				stream.Close()
				return false
			}
			dest = &data
		}
		n, err := io.Copy(dest, io.LimitReader(stream, int64(f.UncompressedSize64)+1))
		stream.Close()
		if err != nil || uint64(n) != f.UncompressedSize64 {
			return false
		}
		switch name {
		case "mimetype":
			if strings.TrimSpace(data.String()) != "application/epub+zip" {
				return false
			}
		case "META-INF/container.xml":
			var container struct {
				Files []struct {
					Path string `xml:"full-path,attr"`
				} `xml:"rootfiles>rootfile"`
			}
			if xml.Unmarshal(data.Bytes(), &container) != nil || len(container.Files) != 1 {
				return false
			}
			pkg = container.Files[0].Path
		}
	}
	file := members[pkg]
	if members["mimetype"] == nil || file == nil || file.UncompressedSize64 > 4<<20 {
		return false
	}
	stream, err := file.Open()
	if err != nil {
		return false
	}
	defer stream.Close()
	var opf struct {
		Items []struct {
			Href string `xml:"href,attr"`
		} `xml:"manifest>item"`
	}
	if xml.NewDecoder(stream).Decode(&opf) != nil || len(opf.Items) == 0 {
		return false
	}
	seen := make(map[string]bool)
	for _, item := range opf.Items {
		href, err := url.PathUnescape(item.Href)
		if err != nil || href == "" || path.IsAbs(href) || strings.ContainsAny(href, ":\\\x00") {
			return false
		}
		name := path.Join(path.Dir(pkg), href)
		if seen[name] || members[name] == nil {
			return false
		}
		seen[name] = true
	}
	return true
}
