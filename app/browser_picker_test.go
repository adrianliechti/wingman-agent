// Adapted from Scout app/desktop/picker_test.go (MIT, Adrian Liechti).
package main

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/adrianliechti/go-shell"
	"github.com/adrianliechti/scout/browser"
)

func TestNativeFilePicker(t *testing.T) {
	dir := t.TempDir()
	paths := []string{filepath.Join(dir, "a.txt"), filepath.Join(dir, "b.txt")}
	for _, path := range paths {
		if err := os.WriteFile(path, []byte("hello"), 0600); err != nil {
			t.Fatal(err)
		}
	}
	for _, multiple := range []bool{false, true} {
		p := nativePicker{files: func(o shell.FilePickerOptions) ([]string, error) {
			if o.Multiple != multiple || !strings.Contains(o.Title, "example.org") ||
				!slices.Contains(o.Extensions, "txt") || !slices.Contains(o.Extensions, "png") {
				t.Fatalf("picker options: %+v", o)
			}
			return paths, nil
		}}
		files, err := p.pick(t.Context(), browser.FilePickerOptions{Origin: "https://example.org", Multiple: multiple, Accept: " .TXT, image/*"})
		want := 1
		if multiple {
			want = 2
		}
		if err != nil || len(files) != want {
			t.Fatalf("multiple=%v: %d files, %v", multiple, len(files), err)
		}
		for i, f := range files {
			if f.Name != filepath.Base(paths[i]) || f.RelativePath != "" || f.Type != "text/plain" ||
				f.LastModified.IsZero() || string(f.Data) != "hello" {
				t.Errorf("file %d: %+v", i, f)
			}
		}
	}
}

func TestNativeFolderPicker(t *testing.T) {
	root := t.TempDir()
	dir := filepath.Join(root, "chosen")
	if err := os.MkdirAll(filepath.Join(dir, "sub"), 0700); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"chosen/a.txt", "chosen/sub/b.txt", "outside.txt"} {
		if err := os.WriteFile(filepath.Join(root, name), []byte(name), 0600); err != nil {
			t.Fatal(err)
		}
	}
	// Creating a symlink can require extra privileges on Windows.
	if err := os.Symlink(filepath.Join(root, "outside.txt"), filepath.Join(dir, "link")); err != nil {
		t.Logf("symlink unavailable: %v", err)
	}
	opts := browser.FilePickerOptions{Origin: "https://example.org", Directory: true}
	confirmations := 0
	p := nativePicker{
		folder: func(string) (string, error) { return dir, nil },
		confirm: func(title, message string) (bool, error) {
			if !strings.Contains(title, "2 files") || !strings.Contains(title, opts.Origin) || !strings.Contains(message, "chosen") {
				t.Fatalf("confirmation %q %q", title, message)
			}
			confirmations++
			return confirmations == 2, nil
		},
	}
	if files, err := p.pick(t.Context(), opts); err != nil || len(files) != 0 || confirmations != 1 {
		t.Fatalf("declined folder: %d files, %v", len(files), err)
	}
	files, err := p.pick(t.Context(), opts)
	if err != nil || len(files) != 2 || confirmations != 2 {
		t.Fatalf("selected folder: %d files, %v", len(files), err)
	}
	for i, want := range []string{"chosen/a.txt", "chosen/sub/b.txt"} {
		if f := files[i]; f.Name != filepath.Base(want) || f.RelativePath != want || string(f.Data) != want {
			t.Errorf("file %d: %+v", i, f)
		}
	}
}

func TestNativePickerCanceled(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	p := nativePicker{
		files:  func(shell.FilePickerOptions) ([]string, error) { return nil, nil },
		folder: func(string) (string, error) { cancel(); return "unread", nil },
	}
	if files, err := p.pick(ctx, browser.FilePickerOptions{}); err != nil || len(files) != 0 {
		t.Fatalf("dismissed: %d files, %v", len(files), err)
	}
	if files, err := p.pick(ctx, browser.FilePickerOptions{Directory: true}); !errors.Is(err, context.Canceled) || len(files) != 0 {
		t.Fatalf("navigated away: %d files, %v", len(files), err)
	}
}

func TestSelectionLimit(t *testing.T) {
	f, err := os.CreateTemp(t.TempDir(), "large")
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	if err := f.Truncate(6); err != nil {
		t.Fatal(err)
	}
	if _, err := readSelectedFile(f, 5); !errors.Is(err, errLargeSelection) {
		t.Fatalf("read past remaining budget: %v", err)
	}
}
