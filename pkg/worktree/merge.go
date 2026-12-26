package worktree

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
)

// Update is a new version of one file of the source directory. Before is what
// the merge read; whoever writes the update checks that it still is there.
type Update struct {
	Path string // Relative to the source directory, slash-separated.

	Before       []byte
	BeforeExists bool
	BeforeMode   os.FileMode

	After       []byte
	AfterExists bool
	AfterMode   os.FileMode
}

// Conflict is a file that both sides changed in ways that do not combine.
type Conflict struct {
	Path   string
	Reason string
}

// Merge combines collected work with the current files of the source, which may
// have moved on since the agent started. It writes nothing. paths selects
// files; empty selects all.
func (c *Checkout) Merge(ctx context.Context, root *os.Root, paths []string) (updates []Update, conflicts []Conflict, err error) {
	base, head := c.resolve(ctx, "base"), c.resolve(ctx, "head")
	if base == "" || head == "" {
		return nil, nil, fmt.Errorf("agent %s has no changes to apply", c.ID)
	}
	list, err := c.source.diffTrees(ctx, base, head)
	if err != nil {
		return nil, nil, err
	}
	list = slices.DeleteFunc(list, func(change treeChange) bool { return !strings.HasPrefix(change.path, c.prefix) })
	if len(paths) > 0 {
		for _, path := range paths {
			if !slices.ContainsFunc(list, func(change treeChange) bool { return change.path == c.prefix+path }) {
				return nil, nil, fmt.Errorf("agent %s did not change %s", c.ID, path)
			}
		}
		list = slices.DeleteFunc(list, func(change treeChange) bool {
			return !slices.Contains(paths, strings.TrimPrefix(change.path, c.prefix))
		})
	}

	// Read the files before the snapshot that decides how to merge them. An
	// edit in between makes the two disagree and is caught when they are
	// written, never merged from the wrong version.
	for _, change := range list {
		update := Update{Path: strings.TrimPrefix(change.path, c.prefix)}
		name := filepath.FromSlash(update.Path)
		info, err := root.Lstat(name)
		switch {
		case errors.Is(err, os.ErrNotExist):
		case err != nil:
			return nil, nil, err
		case !info.Mode().IsRegular():
			conflicts = append(conflicts, Conflict{update.Path, "it is not a regular file here"})
			continue
		default:
			if update.Before, err = readFile(root, name); err != nil {
				return nil, nil, err
			}
			update.BeforeExists, update.BeforeMode = true, info.Mode().Perm()
		}
		updates = append(updates, update)
	}
	tree, err := c.source.snapshotTree(ctx)
	if err != nil {
		return nil, nil, fmt.Errorf("record the current files: %w", err)
	}
	moved, err := c.source.diffTrees(ctx, base, tree)
	if err != nil {
		return nil, nil, err
	}

	merged := updates[:0]
	for _, update := range updates {
		change := list[slices.IndexFunc(list, func(change treeChange) bool { return change.path == c.prefix+update.Path })]
		ours := change.from
		if i := slices.IndexFunc(moved, func(m treeChange) bool { return m.path == change.path }); i >= 0 {
			ours = moved[i].to
		}
		if ours == change.to {
			continue // Both sides arrived at the same file.
		}
		if reason, err := c.mergeFile(ctx, &update, change, ours); err != nil {
			return nil, nil, err
		} else if reason != "" {
			conflicts = append(conflicts, Conflict{update.Path, reason})
			continue
		}
		merged = append(merged, update)
	}
	return merged, conflicts, nil
}

func (c *Checkout) mergeFile(ctx context.Context, update *Update, change treeChange, ours entry) (conflict string, err error) {
	base, theirs := change.from, change.to
	if theirs.exists() && !theirs.regular() || base.exists() && !base.regular() || ours.exists() && !ours.regular() {
		return "symbolic links are not applied", nil
	}
	if update.BeforeExists != ours.exists() {
		if update.BeforeExists {
			return "an ignored file is in its place", nil
		}
		return "it changed while the changes were merged", nil
	}
	if !theirs.exists() {
		if ours != base {
			return "the agent deleted it, but it changed here", nil
		}
		return "", nil
	}
	update.AfterExists = true
	update.AfterMode = update.BeforeMode
	if update.AfterMode == 0 {
		update.AfterMode = 0o644
	}
	if theirs.mode != base.mode {
		if theirs.mode == "100755" {
			update.AfterMode |= 0o111
		} else {
			update.AfterMode &^= 0o111
		}
	}
	theirContent, err := c.source.fileContent(ctx, change.path, theirs.hash)
	if err != nil {
		return "", err
	}
	switch {
	case ours == base || ours.hash == base.hash:
		update.After = theirContent
		return "", nil
	case !ours.exists():
		return "the agent changed it, but it was deleted here", nil
	case theirs.hash == base.hash || theirs.hash == ours.hash:
		update.After = update.Before
		return "", nil
	}
	var baseContent []byte
	if base.exists() {
		if baseContent, err = c.source.fileContent(ctx, change.path, base.hash); err != nil {
			return "", err
		}
	}
	if isBinary(update.Before) || isBinary(theirContent) || isBinary(baseContent) {
		return "both sides changed a binary file", nil
	}
	after, clean, err := c.source.mergeText(ctx, update.Before, baseContent, theirContent)
	if err != nil {
		return "", err
	}
	if !clean {
		if !base.exists() {
			return "both sides added it with different contents", nil
		}
		return "both sides changed the same lines", nil
	}
	update.After = after
	return "", nil
}

func (r *repository) mergeText(ctx context.Context, ours, base, theirs []byte) (merged []byte, clean bool, err error) {
	dir, err := os.MkdirTemp("", "wingman-merge-")
	if err != nil {
		return nil, false, err
	}
	defer os.RemoveAll(dir)
	args := []string{"merge-file", "-p", "--quiet"}
	for name, content := range map[string][]byte{"ours": ours, "base": base, "theirs": theirs} {
		if err := os.WriteFile(filepath.Join(dir, name), content, 0o600); err != nil {
			return nil, false, err
		}
	}
	for _, name := range []string{"ours", "base", "theirs"} {
		args = append(args, filepath.Join(dir, name))
	}
	merged, err = r.run(ctx, call{args: args})
	// The status counts the conflicts; Git reports errors from 128 on.
	if code := exitCode(err); err != nil && code > 0 && code < 128 {
		return nil, false, nil
	}
	return merged, err == nil, err
}

// Applied records that updates of the collected work were written: all of it,
// or the given paths. The rest stays pending.
func (c *Checkout) Applied(ctx context.Context, paths []string) error {
	base, head := c.resolve(ctx, "base"), c.resolve(ctx, "head")
	if base == "" || head == "" {
		return nil
	}
	if len(paths) == 0 {
		return c.forget(ctx)
	}
	list, err := c.source.diffTrees(ctx, base, head)
	if err != nil {
		return err
	}
	dir, err := os.MkdirTemp("", "wingman-index-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(dir)
	env := []string{"GIT_INDEX_FILE=" + filepath.Join(dir, "index")}
	if _, err := c.source.run(ctx, call{env: env, args: []string{"read-tree", base}}); err != nil {
		return err
	}
	var entries bytes.Buffer
	for _, change := range list {
		if slices.Contains(paths, strings.TrimPrefix(change.path, c.prefix)) {
			mode, hash := change.to.mode, change.to.hash
			if !change.to.exists() {
				mode = "0"
			}
			fmt.Fprintf(&entries, "%s %s\t%s\x00", mode, hash, change.path)
		}
	}
	if _, err := c.source.run(ctx, call{env: env, stdin: entries.Bytes(), args: []string{"update-index", "-z", "--index-info"}}); err != nil {
		return err
	}
	tree, err := c.source.run(ctx, call{env: env, args: []string{"write-tree"}})
	if err != nil {
		return err
	}
	next, err := c.source.commitTree(ctx, strings.TrimSpace(string(tree)), base, "Applied changes by agent "+c.ID)
	if err != nil {
		return err
	}
	headTree, err := c.source.git(ctx, "rev-parse", "--verify", head+"^{tree}")
	if err != nil {
		return err
	}
	return c.record(ctx, next, headTree)
}

func isBinary(data []byte) bool {
	return bytes.IndexByte(data[:min(len(data), 8000)], 0) >= 0
}

func readFile(root *os.Root, name string) ([]byte, error) {
	file, err := root.Open(name)
	if err != nil {
		return nil, err
	}
	defer file.Close()
	return io.ReadAll(file)
}
