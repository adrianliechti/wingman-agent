package worktree

import (
	"bytes"
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/go-git/go-git/v6/plumbing"
	"github.com/go-git/go-git/v6/plumbing/filemode"
	"github.com/go-git/go-git/v6/utils/diff"
	"github.com/sergi/go-diff/diffmatchpatch"

	"github.com/adrianliechti/wingman-agent/internal/sandboxpolicy"
	"github.com/adrianliechti/wingman-agent/pkg/vfs"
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
	Path   string `json:"path"`
	Reason string `json:"reason"`
}

// Merge combines collected work with the current files of the source, which may
// have moved on since the agent started. It writes nothing. paths selects
// files; empty selects all.
func (c *Checkout) Merge(ctx context.Context, root *os.Root, paths []string) (updates []Update, conflicts []Conflict, err error) {
	p, err := c.Pending(ctx)
	if err != nil {
		return nil, nil, err
	}
	if p == nil {
		return nil, nil, fmt.Errorf("agent %s has no changes to apply", c.ID)
	}
	if len(paths) == 0 {
		paths = nil
	}
	plan, err := c.plan(ctx, vfs.FromRoot(root), p, paths, "", nil)
	if err != nil {
		return nil, nil, err
	}
	return plan.updates, plan.conflicts, nil
}

type mergePlan struct {
	revision  string
	updates   []Update
	conflicts []Conflict
	applied   []string // Includes selected files that are already identical.
}

func (c *Checkout) plan(ctx context.Context, root *vfs.Root, pending *Pending, paths []string, revision string, preview *Preview) (*mergePlan, error) {
	if revision != "" && !strings.HasPrefix(revision, pending.Base+":"+pending.Head+":") {
		return nil, ErrStale
	}
	selected, err := selectPaths(pending, paths)
	if err != nil {
		return nil, err
	}
	// Read only the destination paths named by this result. In particular,
	// preview must not add unrelated user files to the Git object store.
	tracked, err := c.source.tracked()
	if err != nil {
		return nil, err
	}
	source, err := os.OpenRoot(c.source.state.Root)
	if err != nil {
		return nil, err
	}
	defer source.Close()
	ignore, err := c.source.ignores(ctx, source)
	if err != nil {
		return nil, err
	}
	plan := &mergePlan{}
	remaining := maxPreviewTotal
	digest := sha256.New()
	// These settings can change the bytes or modes we write even if the
	// working files themselves have not changed.
	fmt.Fprintf(digest, "%q %t\n", c.source.autoCRLF, c.source.fileMode)
	raw := sha256.New()
	var buf []byte
	hasher := plumbing.NewHasher(plumbing.NewHash(c.source.state.Head).Format(), plumbing.BlobObject, 0)
	for i, file := range pending.Changes {
		if !selected[file.Path] && revision == "" {
			continue
		}
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		change := pending.entries[i]
		update := Update{Path: file.Path}
		name := file.Path
		var ours entry
		var current []byte
		var conflict string
		raw.Reset()
		limit := min(remaining, maxPreviewFile)
		omitted := false
		info, err := root.Lstat(name)
		switch {
		case os.IsNotExist(err):
			if tracked[change.path].skip {
				conflict = "it is outside the sparse checkout"
			}
		case err != nil:
			return nil, err
		case !info.Mode().IsRegular():
			conflict = "it is not a regular file here"
		default:
			if !tracked[change.path].exists() {
				ignored, err := ignore.Ignored(change.path, false)
				if err != nil {
					return nil, err
				}
				if ignored {
					conflict = "an ignored file is in its place"
					break
				}
			}
			update.BeforeExists, update.BeforeMode = true, info.Mode().Perm()
			// A review of a large file usually needs just its hash. Only
			// materialize it for a three-way merge or an actual write.
			if !selected[file.Path] || preview != nil && info.Size() > int64(limit) {
				if buf == nil {
					buf = make([]byte, 64<<10)
				}
				ours, err = c.source.fileEntry(root, name, tracked[change.path].entry, hasher, buf, raw)
				if err != nil {
					return nil, err
				}
				if !selected[file.Path] || ours == change.to || ours.hash == change.from.hash || !change.to.exists() || !change.from.exists() {
					omitted = ours != change.to
					break
				}
				raw.Reset()
			}
			update.Before, err = root.ReadFile(name)
			if err != nil {
				return nil, err
			}
			raw.Write(update.Before)
			ours.mode, err = c.source.mode(info.Mode(), tracked[change.path].entry)
			if err != nil {
				return nil, err
			}
			current = c.source.clean(update.Before)
			hasher.Reset(plumbing.BlobObject, int64(len(current)))
			hasher.Write(current)
			ours.hash = hasher.Sum()
		}
		// A subset must validate against the same revision as the complete
		// preview. File replacement checks the selected bytes again at write.
		fmt.Fprintf(digest, "%q %o %o %s %q %x\n", file.Path, update.BeforeMode, ours.mode, ours.hash, conflict, raw.Sum(nil))
		if !selected[file.Path] {
			continue
		}
		identical := conflict == "" && ours == change.to
		if !identical && conflict == "" {
			// A clean replacement can skip the blob entirely for a large
			// preview. Three-way merges need the contents to find conflicts.
			afterLimit := -1
			if omitted {
				afterLimit = 0
			} else if preview != nil && ours.hash == change.from.hash {
				afterLimit = max(0, limit-len(update.Before))
			}
			conflict, err = c.mergeFile(ctx, &update, change, ours, current, afterLimit)
			if preview != nil && errors.Is(err, errPreviewLimit) {
				omitted = true
			} else if err != nil {
				return nil, err
			}
			if conflict == "" && sandboxpolicy.CheckWrite(c.Source, filepath.FromSlash(name)) != nil {
				conflict = "protected configuration"
			}
		}
		if preview != nil {
			f := &preview.Files[i]
			f.Path, f.Status, f.Identical, f.Conflict = file.Path, file.Status, identical, conflict
			if omitted {
				f.Omitted = previewLimit
			}
			if err := c.source.previewFile(ctx, f, change, update, limit); err != nil {
				return nil, err
			}
			remaining -= len(f.Before) + len(f.After)
			continue
		}
		if conflict != "" {
			plan.conflicts = append(plan.conflicts, Conflict{file.Path, conflict})
			continue
		}
		plan.applied = append(plan.applied, update.Path)
		if !identical {
			plan.updates = append(plan.updates, update)
		}
	}
	plan.revision = fmt.Sprintf("%s:%s:%x", pending.Base, pending.Head, digest.Sum(nil))
	if revision != "" && plan.revision != revision {
		return nil, ErrStale
	}
	return plan, nil
}

func (c *Checkout) mergeFile(ctx context.Context, update *Update, change treeChange, ours entry, current []byte, afterLimit int) (conflict string, err error) {
	base, theirs := change.from, change.to
	if theirs.exists() && !theirs.regular() || base.exists() && !base.regular() || ours.exists() && !ours.regular() {
		return "symbolic links are not applied", nil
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
		if theirs.mode == filemode.Executable {
			update.AfterMode |= 0o111
		} else {
			update.AfterMode &^= 0o111
		}
	}
	if ours.hash == base.hash {
		theirContent, err := c.source.fileContent(ctx, theirs.hash, afterLimit)
		if err != nil {
			return "", err
		}
		update.After = c.source.worktreeBytes(theirContent)
		return "", nil
	}
	if !ours.exists() {
		return "the agent changed it, but it was deleted here", nil
	}
	if theirs.hash == base.hash || theirs.hash == ours.hash {
		update.After = update.Before
		return "", nil
	}
	if !base.exists() {
		return "both sides added it with different contents", nil
	}
	theirContent, err := c.source.fileContent(ctx, theirs.hash, -1)
	if err != nil {
		return "", err
	}
	baseContent, err := c.source.fileContent(ctx, base.hash, -1)
	if err != nil {
		return "", err
	}
	if isBinary(current) || isBinary(theirContent) || isBinary(baseContent) {
		return "both sides changed a binary file", nil
	}
	after, clean, err := mergeText(ctx, current, baseContent, theirContent)
	if err != nil {
		return "", err
	}
	if !clean {
		return "both sides changed the same lines", nil
	}
	update.After = c.source.worktreeBytes(after)
	return "", nil
}

// lineEdit replaces a byte range of base. Diff works on whole lines, so a
// newline or a missing final newline belongs to the edit that changed it.
type lineEdit struct {
	start, end int
	text       string
}

func lineEdits(base, modified string) []lineEdit {
	var edits []lineEdit
	offset := 0
	for _, part := range diff.DoWithTimeout(base, modified, 2*time.Second) {
		if part.Type == diffmatchpatch.DiffEqual {
			offset += len(part.Text)
			continue
		}
		if len(edits) == 0 || edits[len(edits)-1].end != offset {
			edits = append(edits, lineEdit{start: offset, end: offset})
		}
		last := &edits[len(edits)-1]
		if part.Type == diffmatchpatch.DiffDelete {
			offset += len(part.Text)
			last.end = offset
		} else {
			last.text += part.Text
		}
	}
	return edits
}

// Combine disjoint edits in base order. Identical hunks need only one copy.
// When touching hunks differ, leave the file pending for a person to review.
func mergeText(ctx context.Context, ours, base, theirs []byte) ([]byte, bool, error) {
	a := lineEdits(string(base), string(ours))
	b := lineEdits(string(base), string(theirs))
	var merged bytes.Buffer
	at := 0
	for len(a)+len(b) > 0 {
		if err := ctx.Err(); err != nil {
			return nil, false, err
		}
		if len(a) == 0 || len(b) > 0 && b[0].start < a[0].start {
			a, b = b, a
		}
		next := a[0]
		a = a[1:]
		if len(b) > 0 && next.end >= b[0].start {
			if next != b[0] {
				return nil, false, nil
			}
			b = b[1:]
		}
		merged.Write(base[at:next.start])
		merged.WriteString(next.text)
		at = next.end
	}
	merged.Write(base[at:])
	return merged.Bytes(), true, nil
}

// Applied records that updates of the collected work were written: all of it,
// or the given paths. The rest stays pending.
func (c *Checkout) Applied(ctx context.Context, paths []string) error {
	if err := c.lock(); err != nil {
		return err
	}
	defer c.release()
	p, err := c.Pending(ctx)
	if err != nil || p == nil {
		return err
	}
	if len(paths) == 0 {
		paths = nil
	}
	return c.markApplied(ctx, p, paths)
}

func (c *Checkout) markApplied(ctx context.Context, p *Pending, paths []string) error {
	selected, err := selectPaths(p, paths)
	if err != nil {
		return err
	}
	count := 0
	for _, take := range selected {
		if take {
			count++
		}
	}
	if count == len(p.Changes) && p.Outside == 0 {
		return c.changeRefs(ctx, *p, Pending{})
	}
	if count == 0 {
		return nil
	}
	files, err := c.source.treeFiles(ctx, p.Base)
	if err != nil {
		return err
	}
	for i, change := range p.entries {
		if !selected[p.Changes[i].Path] {
			continue
		}
		if change.to.exists() {
			files[change.path] = change.to
		} else {
			delete(files, change.path)
		}
	}
	tree, err := c.source.writeTree(ctx, files)
	if err != nil {
		return err
	}
	next, err := c.source.commitTree(ctx, tree, p.Base, "Applied changes by agent "+c.ID)
	if err != nil {
		return err
	}
	headTree, err := c.source.commitTreeID(p.Head)
	if err != nil {
		return err
	}
	return c.record(ctx, *p, next, headTree)
}

func isBinary(data []byte) bool {
	return bytes.IndexByte(data[:min(len(data), 8000)], 0) >= 0
}
