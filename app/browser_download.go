// Adapted from Scout app/desktop/download.go (MIT, Adrian Liechti).
package main

import (
	"context"
	"io"
	"os"
	"path/filepath"

	"github.com/adrianliechti/go-shell"
	"github.com/adrianliechti/scout/browser"
)

func saveDownload(ctx context.Context, d browser.Download) error {
	err := saveWithDialog(ctx, d, shell.SaveFile)
	if err != nil && ctx.Err() == nil {
		_ = shell.ShowMessage("Download failed", "Scout could not save "+d.Name+".")
	}
	return err
}

func saveWithDialog(ctx context.Context, d browser.Download, choose func(shell.SaveFileOptions) (string, error)) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	dst, err := choose(shell.SaveFileOptions{Title: "Save Download", Name: d.Name})
	if err != nil || dst == "" {
		return err // canceled or the dialog failed
	}
	if err := ctx.Err(); err != nil {
		return err
	}

	// Keep an existing destination intact until the whole response has
	// arrived. The temporary file is on the same volume as the destination.
	f, err := os.CreateTemp(filepath.Dir(dst), ".scout-download-*")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	n, err := io.Copy(f, d.Body)
	closeErr := f.Close()
	if err != nil {
		return err
	}
	if closeErr != nil {
		return closeErr
	}
	if d.Size >= 0 && n != d.Size {
		return io.ErrUnexpectedEOF
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	return os.Rename(f.Name(), dst)
}
