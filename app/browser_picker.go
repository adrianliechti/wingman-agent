// Adapted from Scout app/desktop/picker.go (MIT, Adrian Liechti).
package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"mime"
	"os"
	"path/filepath"
	"strings"

	"github.com/adrianliechti/go-shell"
	"github.com/adrianliechti/scout/browser"
)

// Scout materializes a selection in memory before creating JavaScript Files.
// Bound the whole selection, including a recursively selected directory.
const (
	maxSelectionBytes = 128 << 20
	maxSelectionFiles = 10000
)

var errLargeSelection = errors.New("Select up to 10,000 files totaling at most 128 MiB.")

func pickFiles(ctx context.Context, opts browser.FilePickerOptions) ([]browser.InputFile, error) {
	p := nativePicker{shell.PickFiles, shell.PickFolder, shell.Confirm}
	files, err := p.pick(ctx, opts)
	if err != nil && ctx.Err() == nil {
		message := "Scout could not read the selected files."
		if errors.Is(err, errLargeSelection) {
			message = err.Error()
		}
		_ = shell.ShowMessage("File selection", message)
	}
	return files, err
}

type nativePicker struct {
	files   func(shell.FilePickerOptions) ([]string, error)
	folder  func(string) (string, error)
	confirm func(string, string) (bool, error)
}

func (p nativePicker) pick(ctx context.Context, opts browser.FilePickerOptions) ([]browser.InputFile, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	site := opts.Origin
	if site == "" || site == "null" {
		site = "this page"
	}
	if opts.Directory {
		dir, err := p.folder("Choose a folder for " + site)
		if err != nil || dir == "" {
			return nil, err
		}
		return p.directory(ctx, site, dir)
	}
	title := "Choose a file for "
	if opts.Multiple {
		title = "Choose files for "
	}
	paths, err := p.files(shell.FilePickerOptions{
		Title: title + site, Multiple: opts.Multiple, Extensions: acceptExtensions(opts.Accept),
	})
	if err != nil || len(paths) == 0 {
		return nil, err
	}
	if !opts.Multiple {
		paths = paths[:1]
	}
	return readSelection(ctx, os.Open, paths, "")
}

// Enumerate the folder once. Only after confirmation read those entries,
// through the same root, without traversing symlinks or special files.
func (p nativePicker) directory(ctx context.Context, site, dir string) ([]browser.InputFile, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	root, err := os.OpenRoot(dir)
	if err != nil {
		return nil, err
	}
	defer root.Close()
	var paths []string
	err = fs.WalkDir(root.FS(), ".", func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.Type().IsRegular() {
			paths = append(paths, path)
			if len(paths) > maxSelectionFiles {
				return errLargeSelection
			}
		}
		return ctx.Err()
	})
	if err != nil || len(paths) == 0 {
		return nil, err
	}
	name := filepath.Base(dir)
	files := fmt.Sprintf("%d files", len(paths))
	if len(paths) == 1 {
		files = "1 file"
	}
	ok, err := p.confirm("Share "+files+" with "+site+"?",
		fmt.Sprintf("This gives the site all files in %q and its subfolders, including hidden files.", name))
	if err != nil || !ok {
		return nil, err
	}
	return readSelection(ctx, root.Open, paths, name+"/")
}

func readSelection(ctx context.Context, open func(string) (*os.File, error), paths []string, prefix string) ([]browser.InputFile, error) {
	if len(paths) > maxSelectionFiles {
		return nil, errLargeSelection
	}
	var files []browser.InputFile
	remaining := int64(maxSelectionBytes)
	for _, path := range paths {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		f, err := open(path)
		if err != nil {
			return nil, err
		}
		file, err := readSelectedFile(f, remaining)
		f.Close()
		if err != nil {
			return nil, err
		}
		if prefix != "" {
			file.RelativePath = prefix + path // fs.WalkDir uses slashes on all platforms
		}
		remaining -= int64(len(file.Data))
		files = append(files, file)
	}
	return files, nil
}

func readSelectedFile(f *os.File, remaining int64) (browser.InputFile, error) {
	st, err := f.Stat()
	if err != nil {
		return browser.InputFile{}, err
	}
	if !st.Mode().IsRegular() {
		return browser.InputFile{}, errors.New("not a regular file")
	}
	if st.Size() > remaining {
		return browser.InputFile{}, errLargeSelection
	}
	data, err := io.ReadAll(io.LimitReader(f, remaining+1))
	if err != nil {
		return browser.InputFile{}, err
	}
	if int64(len(data)) > remaining {
		return browser.InputFile{}, errLargeSelection
	}
	typ, _, _ := strings.Cut(mime.TypeByExtension(filepath.Ext(st.Name())), ";")
	return browser.InputFile{Name: st.Name(), LastModified: st.ModTime(), Type: typ, Data: data}, nil
}

// Native panels take extensions. Treat accept as a chooser hint, never as
// permission to read anything outside the selection.
func acceptExtensions(accept string) []string {
	var extensions []string
	for token := range strings.SplitSeq(strings.ToLower(accept), ",") {
		token = strings.TrimSpace(token)
		switch token {
		case "image/*":
			extensions = append(extensions, "png", "jpg", "jpeg", "gif", "webp", "svg", "avif", "heic", "bmp", "tif", "tiff", "ico")
		case "audio/*":
			extensions = append(extensions, "mp3", "aac", "m4a", "wav", "ogg", "opus", "flac")
		case "video/*":
			extensions = append(extensions, "mp4", "mov", "m4v", "webm", "avi", "mkv", "ogv")
		default:
			if ext, ok := strings.CutPrefix(token, "."); ok && ext != "" {
				extensions = append(extensions, ext)
			} else if types, err := mime.ExtensionsByType(token); err == nil {
				extensions = append(extensions, types...)
			}
		}
	}
	return extensions
}
