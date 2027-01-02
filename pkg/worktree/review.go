package worktree

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"unicode/utf8"

	"github.com/adrianliechti/wingman-agent/pkg/harness/tool"
	"github.com/adrianliechti/wingman-agent/pkg/harness/tool/fs"
	"github.com/adrianliechti/wingman-agent/pkg/vfs"
	"github.com/go-git/go-git/v6/plumbing/filemode"
	"github.com/go-git/go-git/v6/plumbing/object"
)

var (
	errPreviewLimit = errors.New(previewLimit)
	ErrNoPending    = errors.New("no pending changes")
	ErrStale        = errors.New("the worktree or destination changed since the preview. Review the changes again")
	taskID          = regexp.MustCompile("^[0-9a-f]{8}$")
	agentID         = regexp.MustCompile("^[0-9a-f]{8}-[0-9a-f]{4}$")
)

// AgentName is the repository-wide name of an agent's private checkout.
// Short task ids are unique only within a single session.
func AgentName(id string) string { return id[:min(len(id), 13)] }

// SavedAgent returns a review link only while the agent has pending changes.
func SavedAgent(ctx context.Context, dir, id string) string {
	name := AgentName(id)
	if !agentID.MatchString(name) {
		return ""
	}
	c, err := Open(ctx, dir, name)
	if err != nil {
		return ""
	}
	defer c.Close()
	if c.resolve(ctx, "head") == "" {
		return ""
	}
	return name
}

// OpenAgent finds saved work after a task has left the bounded session history.
// Only a complete task id may abbreviate an agent id. Never guess on a collision.
func OpenAgent(ctx context.Context, dir, id string) (*Checkout, error) {
	if agentID.MatchString(id) {
		return Open(ctx, dir, id)
	}
	if !taskID.MatchString(id) {
		return nil, fmt.Errorf("no agent with id %s", id)
	}
	repo, err := openRepository(ctx, dir)
	if err != nil {
		return nil, err
	}
	defer repo.repo.Close()
	refs, err := repo.agentRefs(ctx)
	if err != nil {
		return nil, err
	}
	var match string
	for name, p := range refs {
		if p.Base == "" || !strings.HasPrefix(name, id+"-") || !agentID.MatchString(name) {
			continue
		}
		if match != "" {
			return nil, fmt.Errorf("several agents match %s. Use the full id from wingman worktree list", id)
		}
		match = name
	}
	if match == "" {
		return nil, fmt.Errorf("no agent with id %s", id)
	}
	return Open(ctx, dir, match)
}

// selectPaths returns a set so that aliases and duplicates can never retire an
// unselected file. Preserve whitespace in real Git names.
func selectPaths(p *Pending, paths []string) (map[string]bool, error) {
	selected := make(map[string]bool, len(p.Changes))
	for _, change := range p.Changes {
		selected[change.Path] = paths == nil
	}
	if paths != nil && len(paths) == 0 {
		return nil, errors.New("paths is empty. Omit it to apply all files")
	}
	for _, path := range paths {
		if !filepath.IsLocal(path) {
			return nil, fmt.Errorf("invalid local path %q", path)
		}
		clean := filepath.ToSlash(filepath.Clean(path))
		if _, ok := selected[clean]; !ok {
			return nil, fmt.Errorf("the agent did not change %s", path)
		}
		selected[clean] = true
	}
	return selected, nil
}

// begin holds the checkout lock throughout recovery, review or application.
// A follow-up cannot resume the agent between writing files and updating refs.
func (c *Checkout) begin(ctx context.Context) (*Pending, error) {
	if err := c.lock(); err != nil {
		return nil, err
	}
	p, err := c.collect(ctx)
	if err == nil && p == nil {
		err = fmt.Errorf("agent %s has %w", c.ID, ErrNoPending)
	}
	if err != nil {
		c.release()
		return nil, err
	}
	return p, nil
}

// Preview describes the result of merging into the current working files.
// For conflicts the two versions show the agent's original change instead.
type Preview struct {
	Base     string        `json:"base"`
	Head     string        `json:"head"`
	Revision string        `json:"revision"`
	Outside  int           `json:"outside"`
	Files    []PreviewFile `json:"files"`
}

type PreviewFile struct {
	Path       string `json:"path"`
	Status     string `json:"status"`
	Before     string `json:"before"`
	After      string `json:"after"`
	BeforeMode uint32 `json:"beforeMode,omitempty"`
	AfterMode  uint32 `json:"afterMode,omitempty"`
	Conflict   string `json:"conflict,omitempty"`
	Identical  bool   `json:"identical,omitempty"`
	Omitted    string `json:"omitted,omitempty"`
}

func (c *Checkout) Preview(ctx context.Context, root *os.Root) (*Preview, error) {
	p, err := c.begin(ctx)
	if err != nil {
		return nil, err
	}
	defer c.release()
	return c.preview(ctx, root, p)
}

const (
	maxPreviewFile  = 1 << 20
	maxPreviewTotal = 8 << 20
	previewLimit    = "Preview size limit reached"
)

func (c *Checkout) preview(ctx context.Context, root *os.Root, p *Pending) (*Preview, error) {
	preview := &Preview{Base: p.Base, Head: p.Head, Outside: p.Outside, Files: make([]PreviewFile, len(p.Changes))}
	plan, err := c.plan(ctx, vfs.FromRoot(root), p, nil, "", preview)
	if err != nil {
		return nil, err
	}
	preview.Revision = plan.revision
	return preview, nil
}

// Render each file while planning the merge, so the preview never retains
// full updates for all the omitted files. On a conflict, show the original
// patch rather than a speculative merge against the user's current files.
func (r *repository) previewFile(ctx context.Context, f *PreviewFile, change treeChange, u Update, limit int) error {
	if f.Identical {
		return nil
	}
	f.BeforeMode, f.AfterMode = uint32(u.BeforeMode), uint32(u.AfterMode)
	if f.Conflict != "" {
		f.BeforeMode, f.AfterMode = 0, 0
		if change.from.exists() && !change.from.regular() || change.to.exists() && !change.to.regular() {
			f.Omitted = "Symbolic link"
			return nil
		}
		var err error
		u.Before, u.After = nil, nil
		if change.from.exists() {
			u.Before, err = r.fileContent(ctx, change.from.hash, limit)
		}
		if err == nil && change.to.exists() {
			u.After, err = r.fileContent(ctx, change.to.hash, limit-len(u.Before))
		}
		if errors.Is(err, errPreviewLimit) {
			f.Omitted = previewLimit
			return nil
		}
		if err != nil {
			return err
		}
	}
	switch {
	case f.Omitted != "" || len(u.Before)+len(u.After) > limit:
		f.Omitted = previewLimit
	case isBinary(u.Before) || isBinary(u.After) || !utf8.Valid(u.Before) || !utf8.Valid(u.After):
		f.Omitted = "Binary file"
	default:
		f.Before, f.After = string(u.Before), string(u.After)
	}
	return nil
}

// Diff returns the original changes in Git's patch format, scoped to Source.
func (c *Checkout) Diff(ctx context.Context, paths ...string) ([]byte, error) {
	p, err := c.begin(ctx)
	if err != nil {
		return nil, err
	}
	defer c.release()
	selected, err := selectPaths(p, paths)
	if err != nil {
		return nil, err
	}
	delta, err := c.source.diff(ctx, p.Base, p.Head)
	if err != nil {
		return nil, err
	}
	var scoped object.Changes
	for _, d := range delta {
		if d.From.TreeEntry.Mode == filemode.Submodule || d.To.TreeEntry.Mode == filemode.Submodule {
			continue
		}
		if d.From.Name != "" && !strings.HasPrefix(d.From.Name, c.prefix) || d.To.Name != "" && !strings.HasPrefix(d.To.Name, c.prefix) {
			continue
		}
		d.From.Name = strings.TrimPrefix(d.From.Name, c.prefix)
		d.To.Name = strings.TrimPrefix(d.To.Name, c.prefix)
		if selected[d.From.Name] || selected[d.To.Name] {
			scoped = append(scoped, d)
		}
	}
	patch, err := scoped.PatchContext(ctx)
	if err != nil {
		return nil, err
	}
	var out bytes.Buffer
	if err := patch.Encode(&out); err != nil {
		return nil, err
	}
	return out.Bytes(), nil
}

type ApplyResult struct {
	Pending     *Pending
	Applied     []string
	Updated     []string
	Conflicts   []Conflict
	Written     []tool.FileChange
	Complete    bool
	RecordError error // Files were written but the pending refs could not be updated.
}

// Apply merges selected changes as one file transaction. A nonempty revision
// requires both the saved work and the destination to match a prior preview.
func (c *Checkout) Apply(ctx context.Context, root *os.Root, paths []string, revision string) (*ApplyResult, error) {
	return c.ApplyTo(ctx, vfs.FromRoot(root), paths, revision)
}

// ApplyTo writes the selected changes through the destination workspace root.
func (c *Checkout) ApplyTo(ctx context.Context, root *vfs.Root, paths []string, revision string) (*ApplyResult, error) {
	p, err := c.begin(ctx)
	if err != nil {
		return nil, err
	}
	defer c.release()
	result, err := c.apply(ctx, root, p, paths, revision)
	if err != nil {
		return nil, err
	}
	// Once written, settle even if the caller disconnected.
	if len(result.Applied) > 0 {
		result.RecordError = c.markApplied(context.WithoutCancel(ctx), p, result.Applied)
	}
	return result, nil
}

func (c *Checkout) apply(ctx context.Context, root *vfs.Root, p *Pending, paths []string, revision string) (*ApplyResult, error) {
	plan, err := c.plan(ctx, root, p, paths, revision, nil)
	if err != nil {
		return nil, err
	}
	result := &ApplyResult{Pending: p, Applied: plan.applied, Conflicts: plan.conflicts}
	files := make([]fs.Replacement, 0, len(plan.updates))
	for _, u := range plan.updates {
		files = append(files, fs.Replacement(u))
		result.Updated = append(result.Updated, u.Path)
	}
	result.Written, result.Complete, err = fs.ReplaceFiles(ctx, root, files)
	if err != nil {
		return nil, fmt.Errorf("nothing was applied: %w", err)
	}
	return result, nil
}

// DiscardPending drops only the reviewed agent result. Subdirectory sessions
// cannot discard files they cannot review.
func (c *Checkout) DiscardPending(ctx context.Context, head string) (int, error) {
	p, err := c.begin(ctx)
	if err != nil {
		return 0, err
	}
	defer c.release()
	if head != "" && p.Head != head {
		return 0, ErrStale
	}
	if p.Outside > 0 {
		return 0, errors.New("some changes are outside this workspace. Review them from the repository root")
	}
	return len(p.Changes), c.changeRefs(ctx, *p, Pending{})
}

// PreviewSession compares a named worktree's files, including uncommitted
// edits, with their common ancestor. Its branch and index stay untouched.
func PreviewSession(ctx context.Context, root *os.Root, name string) (*Preview, error) {
	c, p, err := sessionChanges(ctx, root, name)
	if err != nil {
		return nil, err
	}
	defer c.Close()
	return c.preview(ctx, root, p)
}

// ApplySession copies selected changes from a named worktree. Unlike a
// private agent result, a session's branch and files always remain available.
func ApplySession(ctx context.Context, root *os.Root, name string, paths []string, revision string) (*ApplyResult, error) {
	c, p, err := sessionChanges(ctx, root, name)
	if err != nil {
		return nil, err
	}
	defer c.Close()
	return c.apply(ctx, vfs.FromRoot(root), p, paths, revision)
}

func sessionChanges(ctx context.Context, root *os.Root, name string) (_ *Checkout, _ *Pending, err error) {
	c, err := Open(ctx, root.Name(), name)
	if err != nil {
		return nil, nil, err
	}
	defer func() {
		if err != nil {
			c.Close()
		}
	}()
	other, err := c.sessionRepository(ctx)
	if err != nil {
		return nil, nil, err
	}
	defer other.repo.Close()
	base, err := c.source.mergeBase(other)
	if err != nil {
		return nil, nil, fmt.Errorf("find the branches' common ancestor: %w", err)
	}
	tree, err := other.snapshotTree(ctx)
	if err != nil {
		return nil, nil, fmt.Errorf("read worktree files: %w", err)
	}
	p, err := c.changes(ctx, base, tree)
	return c, p, err
}
