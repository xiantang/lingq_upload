package publishing

import (
	"os"
	"path/filepath"
	"strings"

	"lingq_upload/internal/candidate"
	"lingq_upload/internal/discovery"
)

// preparedReaders indexes local books by exact catalog URL. An empty book
// means there are multiple copies and no automatic choice is safe.
func preparedReaders(root string) (map[string]Book, error) {
	books := make(map[string]Book)
	err := scanBooks(root, func(dir string, b Book) bool {
		data, err := os.ReadFile(filepath.Join(dir, "metadata.json"))
		if err != nil || len(data) > maxMetadata {
			return false
		}
		doc, err := candidate.Parse(data)
		if err != nil || doc.Title != b.Title {
			return false
		}
		ref := preparedSource(doc, filepath.Base(dir))
		if ref == "" {
			return false
		}
		if _, seen := books[ref]; seen {
			books[ref] = Book{}
		} else {
			books[ref] = b
		}
		return false
	})
	return books, err
}

func preparedSource(doc candidate.Document, folder string) string {
	ref := doc.SourceURL
	if ref == "" {
		ref = doc.LegacyURL
	} else if doc.LegacyURL != "" && doc.LegacyURL != ref {
		return ""
	}
	provider := strings.ToLower(strings.TrimSpace(doc.Source))
	if provider == "storybooks canada" && discovery.IsStorybooksCanadaURL(ref) {
		if source, url := readerSource(folder); source != "storybookscanada" || url != ref {
			return ""
		}
		return ref
	}
	reader := provider == "english-e-reader" || provider == "english-e-reader.net" ||
		provider == "english e-reader" ||
		(provider == "" && strings.HasSuffix(strings.ToLower(doc.Title), " - english-e-reader"))
	if ref == "" && reader && !strings.HasPrefix(folder, "upload-") {
		// Older downloads use the exact provider slug as their directory.
		ref = "https://english-e-reader.net/book/" + folder
	}
	if discovery.IsEnglishEReaderBookURL(ref) && (provider == "" || reader) {
		return ref
	}
	return ""
}
