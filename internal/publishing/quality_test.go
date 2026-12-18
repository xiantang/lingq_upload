package publishing

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestCheckAudio(t *testing.T) {
	s := &Service{root: t.TempDir(), runtime: t.TempDir()}
	ctx := context.Background()
	b, err := ReceiveBook(s.root, bookForm(t, "files", append(sampleFiles(t), bookPart{"02.mp3", "second"})))
	if err != nil {
		t.Fatal(err)
	}
	check := func(want error) {
		t.Helper()
		if got := s.CheckAudio(ctx, b.ID); !errors.Is(got, want) {
			t.Fatalf("got %v, want %v", got, want)
		}
	}
	write := func(path, content string) {
		t.Helper()
		if err := os.WriteFile(path, []byte(content), 0600); err != nil {
			t.Fatal(err)
		}
	}
	hold := filepath.Join(s.runtime, "blocked-audio.sha256")
	hash := fmt.Sprintf("%x", sha256.Sum256([]byte("second")))
	other := strings.Repeat("0", 64)
	check(nil)
	write(hold, other+"\n")
	check(nil)
	write(hold, other+"\r\n"+hash+"\n")
	check(ErrAudioGap)
	for _, bad := range []string{"broken", strings.ToUpper(hash), strings.Repeat("g", 64), hash + "\n\n"} {
		write(hold, bad)
		check(errAudioCheck)
	}
	write(hold, hash)
	canceled, cancel := context.WithCancel(ctx)
	cancel()
	if !errors.Is(s.CheckAudio(canceled, b.ID), context.Canceled) {
		t.Fatal("ignored cancellation")
	}
	dir, err := ResolveBook(s.root, b.ID)
	if err != nil {
		t.Fatal(err)
	}
	split := filepath.Join(dir, filepath.Base(dir)+"_splitted")
	if err := os.Mkdir(split, 0700); err != nil {
		t.Fatal(err)
	}
	write(filepath.Join(split, "part.mp3"), "edited")
	check(errInvalidBook)
	list, err := Books(s.root)
	if err != nil || len(list) != 1 {
		t.Fatal("missing split book")
	}
	b = list[0]
	check(nil) // The blocked original in the parent is no longer selected.
	write(hold, fmt.Sprintf("%x", sha256.Sum256([]byte("edited"))))
	check(ErrAudioGap)
	write(filepath.Join(split, "part.mp3"), "changed")
	check(errInvalidBook)
}
