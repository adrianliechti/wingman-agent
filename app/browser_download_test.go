// Adapted from Scout app/desktop/download_test.go (MIT, Adrian Liechti).
package main

import (
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/adrianliechti/go-shell"
	"github.com/adrianliechti/scout/browser"
)

func TestDownloadSave(t *testing.T) {
	for _, tc := range []struct {
		name    string
		size    int64
		cancel  bool
		want    string
		wantErr error
	}{
		{"replace", 3, false, "new", nil},
		{"unknown length", -1, false, "new", nil},
		{"truncated", 10, false, "old", io.ErrUnexpectedEOF},
		{"cancel", 3, true, "old", nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			dst := filepath.Join(dir, "chosen.txt")
			if err := os.WriteFile(dst, []byte("old"), 0600); err != nil {
				t.Fatal(err)
			}
			body := strings.NewReader("new")
			d := browser.Download{Name: "offered.txt", Size: tc.size, Body: io.NopCloser(body)}
			err := saveWithDialog(t.Context(), d, func(o shell.SaveFileOptions) (string, error) {
				if o.Name != "offered.txt" {
					t.Errorf("suggested name %q", o.Name)
				}
				if tc.cancel {
					return "", nil
				}
				return dst, nil
			})
			if !errors.Is(err, tc.wantErr) {
				t.Fatalf("save returned %v, want %v", err, tc.wantErr)
			}
			if tc.cancel && body.Len() != 3 {
				t.Error("read body after cancel")
			}
			if got, err := os.ReadFile(dst); err != nil || string(got) != tc.want {
				t.Fatalf("destination: %q, %v", got, err)
			}
			if entries, err := os.ReadDir(dir); err != nil || len(entries) != 1 {
				t.Fatalf("unexpected files: %v, %v", entries, err)
			}
		})
	}
}

func TestDownloadCanceledDuringTransfer(t *testing.T) {
	dir := t.TempDir()
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	r, w := io.Pipe()
	defer r.Close()
	go func() {
		defer w.Close()
		_, _ = io.WriteString(w, "partial")
		cancel()
	}()
	err := saveWithDialog(ctx, browser.Download{Name: "asset.zip", Body: r, Size: -1}, func(o shell.SaveFileOptions) (string, error) {
		return filepath.Join(dir, o.Name), nil
	})
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("save returned %v", err)
	}
	if entries, err := os.ReadDir(dir); err != nil || len(entries) > 0 {
		t.Fatalf("unexpected files: %v, %v", entries, err)
	}
}
