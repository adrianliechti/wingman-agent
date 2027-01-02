package fs

import (
	"context"
	"fmt"
	"io/fs"
	"path/filepath"
	"unicode/utf8"

	"github.com/adrianliechti/wingman-agent/pkg/harness/tool"
	"github.com/adrianliechti/wingman-agent/pkg/vfs"
)

// Replacement is a new version of one file, prepared from the version Before.
type Replacement struct {
	Path string // Relative to the workspace, slash-separated.

	Before       []byte
	BeforeExists bool
	BeforeMode   fs.FileMode

	After       []byte
	AfterExists bool
	AfterMode   fs.FileMode
}

// ReplaceFiles writes all files or none. It refuses files that are no longer
// what Before says. The changes are returned for turn reviews and undo;
// complete is false when some cannot be recorded, such as binary files.
func ReplaceFiles(ctx context.Context, root *vfs.Root, files []Replacement) (changes []tool.FileChange, complete bool, err error) {
	fileEditMu.Lock()
	defer fileEditMu.Unlock()
	tx := &fileTransaction{}
	complete = true
	for _, file := range files {
		if !filepath.IsLocal(filepath.FromSlash(file.Path)) {
			return nil, false, fmt.Errorf("%s is outside the workspace", file.Path)
		}
		target, err := resolveFileTarget(root.System(), file.Path, root.Name(), nil, "replace file")
		if err != nil {
			return nil, false, err
		}
		if err := checkUndoPath(root, target); err != nil {
			return nil, false, err
		}
		mode := file.AfterMode
		tx.changes = append(tx.changes, fileChange{
			target:        target,
			displayPath:   file.Path,
			before:        file.Before,
			beforePresent: file.BeforeExists,
			beforeMode:    file.BeforeMode,
			after:         file.After,
			afterPresent:  file.AfterExists,
			afterMode:     &mode,
		})
		if isBinaryContent(file.Before) || isBinaryContent(file.After) || !utf8.Valid(file.Before) || !utf8.Valid(file.After) {
			complete = false
			continue
		}
		change := tool.FileChange{
			Path: file.Path, Before: string(file.Before), After: string(file.After),
			BeforeExists: file.BeforeExists, AfterExists: file.AfterExists, Mode: uint32(file.BeforeMode),
		}
		if !file.BeforeExists {
			change.Mode = uint32(file.AfterMode)
		} else if file.AfterExists && file.AfterMode != file.BeforeMode {
			after := uint32(file.AfterMode)
			change.AfterMode = &after
		}
		changes = append(changes, change)
	}
	if err := commitFileTransactionLocked(ctx, root, tx); err != nil {
		return nil, false, err
	}
	return changes, complete, nil
}
