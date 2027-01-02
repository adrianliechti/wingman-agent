package code

import (
	"context"
	"fmt"
	"io/fs"
	"path/filepath"
	"slices"
	"strings"

	"github.com/adrianliechti/go-cli/termtext"
	"github.com/adrianliechti/wingman-agent/pkg/code"
	"github.com/adrianliechti/wingman-agent/pkg/harness"
	toolfs "github.com/adrianliechti/wingman-agent/pkg/harness/tool/fs"
	"github.com/adrianliechti/wingman-agent/pkg/tui/theme"
)

var defaultIgnoreDirs = map[string]bool{
	".git":         true,
	"node_modules": true,
	".svn":         true,
	"__pycache__":  true,
	".venv":        true,
	"vendor":       true,
	"dist":         true,
	"build":        true,
}

type fileMatch struct {
	Path string
	Name string
}

func (a *App) collectFiles() []fileMatch {
	var files []fileMatch
	if a.agent.Workspace().Files == nil {
		return nil // they are on another computer
	}
	fsys := a.agent.Workspace().Files.FS()

	gitignore := toolfs.NewGitignore(context.Background(), fsys)
	ignored := func(path string, isDir bool) bool {
		ignored, _ := gitignore.Ignored(filepath.ToSlash(path), isDir)
		return ignored
	}

	fs.WalkDir(fsys, ".", func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return nil
		}

		if d.IsDir() {
			name := d.Name()

			if name != "." && strings.HasPrefix(name, ".") {
				return filepath.SkipDir
			}

			if defaultIgnoreDirs[name] {
				return filepath.SkipDir
			}

			if name != "." && ignored(path, true) {
				return filepath.SkipDir
			}

			return nil
		}

		if strings.HasPrefix(d.Name(), ".") {
			return nil
		}

		if ignored(path, false) {
			return nil
		}

		files = append(files, fileMatch{
			Path: path,
			Name: d.Name(),
		})

		return nil
	})

	return files
}

// contextFileID normalizes to slashes so pending paths (possibly OS-native)
// and workspace walk paths (always slash) produce the same picker ID.
func contextFileID(path string) string {
	return "file:" + filepath.ToSlash(path)
}

// contextImageIDs returns the picker IDs of images: of the file that an image
// is, or its own.
func contextImageIDs(images []harness.Content, files []fileMatch) []string {
	ids := make([]string, len(images))
	for i, image := range images {
		ids[i] = fmt.Sprintf("image:%d", i)
		if id := contextFileID(image.File.Name); slices.ContainsFunc(files, func(f fileMatch) bool { return contextFileID(f.Path) == id }) {
			ids[i] = id
		}
	}
	return ids
}

// applyContextSelection replaces the pending attachments with the picker
// outcome. Pending files the picker never offered (paths outside the
// workspace, ignored files) ride along in the selection and are kept.
func (a *App) applyContextSelection(images []string, files []fileMatch, ids []string) {
	selected := make(map[string]bool, len(ids))
	for _, id := range ids {
		selected[id] = true
	}

	for i := len(images) - 1; i >= 0; i-- {
		if !selected[images[i]] {
			a.editor.RemoveImage(i)
		}
	}

	offered := make(map[string]bool, len(files))
	var selectedFiles []string
	for _, f := range files {
		id := contextFileID(f.Path)
		offered[id] = true
		if !selected[id] || slices.Contains(images, id) {
			continue
		}
		if image := a.readImage(f.Path); image != nil {
			a.editor.InsertImage(image)
		} else {
			selectedFiles = append(selectedFiles, f.Path)
		}
	}
	for _, path := range a.pendingFiles {
		if id := contextFileID(path); !offered[id] && selected[id] {
			selectedFiles = append(selectedFiles, path)
		}
	}

	a.pendingFiles = selectedFiles
	a.pendingChats = slices.DeleteFunc(slices.Clone(a.pendingChats), func(chat code.ChatRef) bool { return !selected[chatContextID(chat)] })
}

// pasteFiles attaches dropped or copied files: images in the text, others
// beside it. Only images of this computer mean something to an agent on
// another one.
func (a *App) pasteFiles(paths []string) bool {
	_, remote := a.remote()
	var files []string
	var images []*harness.File
	for _, path := range paths {
		path = normalizeFilePath(path, a.agent.Workspace().RootPath)
		if image := a.readImage(path); image != nil {
			images = append(images, image)
		} else if remote {
			return false
		} else if !slices.Contains(a.pendingFiles, path) {
			files = append(files, path)
		}
	}
	for _, image := range images {
		a.editor.InsertImage(image)
	}
	a.pendingFiles = append(a.pendingFiles, files...)
	return len(paths) > 0
}

// readImage returns nil for other files.
func (a *App) readImage(path string) *harness.File {
	data := readAttachedImageFile(path, a.agent.Workspace().RootPath)
	if data == "" {
		return nil
	}
	if _, remote := a.remote(); remote {
		path = filepath.Base(path)
	}
	return &harness.File{Name: path, Data: data}
}

func (a *App) attachmentLines(width int) []string {
	if len(a.pendingFiles)+len(a.pendingChats) == 0 {
		return nil
	}

	t := theme.Default
	chip := func(label string) string {
		return surfaceLine(colored(t.Cyan, " "+label+" "), termtext.Width(label)+2, t.Surface)
	}

	var labels []string
	for _, path := range a.pendingFiles {
		labels = append(labels, filepath.Base(path))
	}
	for _, chat := range a.pendingChats {
		labels = append(labels, "chat: "+chat.Title)
	}

	prefix := cellIndent + " "
	line := prefix
	shown := 0
	for i, label := range labels {
		remaining := len(labels) - i - 1
		candidate := chip(termtext.Truncate(label, 24, "…"))
		extra := ""
		if line != prefix {
			extra = " "
		}
		more := ""
		if remaining > 0 {
			more = " " + dim(fmt.Sprintf("+%d", remaining))
		}
		if termtext.Width(line+extra+candidate+more) > width {
			break
		}
		line += extra + candidate
		shown++
	}
	if shown < len(labels) {
		count := dim(fmt.Sprintf("+%d more", len(labels)-shown))
		if termtext.Width(line+" "+count) <= width {
			line += " " + count
		}
	}
	return []string{termtext.Truncate(line, width, "…")}
}
