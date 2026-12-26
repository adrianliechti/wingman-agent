package worktree

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/adrianliechti/wingman-agent/pkg/changes"
)

// Checkout is the private working copy of one agent. It starts with the files
// of the source checkout as they are, uncommitted ones included, and exists
// only while the agent works: Collect keeps the result as a commit under
// refs/wingman, from which it is applied, discarded or continued.
type Checkout struct {
	ID     string
	Source string // Directory of the agent that delegated the work.
	Dir    string // The same directory in the private checkout.

	source *repository
	prefix string // Source below the top of its checkout, slash-separated.
	root   string
	unlock func() // While the checkout is in use.
}

// Change is one file an agent changed, relative to the source directory.
type Change struct {
	Path   string
	Status string // A, M or D.
}

// Pending is collected work that was not applied yet.
type Pending struct {
	Base    string // Commit the agent started from.
	Head    string // Commit that holds its files.
	Changes []Change
	// Outside counts changes beyond the source directory, which its agent
	// could not have made itself. They are never applied.
	Outside int
}

const refPrefix = "refs/wingman/agents/"

// Open names the private checkout of agent id for work in source, whether or
// not it exists now.
func Open(ctx context.Context, source, id string) (*Checkout, error) {
	if !validName.MatchString(id) {
		return nil, fmt.Errorf("invalid worktree id %q", id)
	}
	repo, err := openRepository(ctx, source)
	if err != nil {
		return nil, err
	}
	if repo.state.Head == "" {
		return nil, errors.New("the repository has no commit yet; a worktree needs one")
	}
	if resolved, err := filepath.EvalSymlinks(source); err == nil {
		source = resolved
	}
	prefix, err := filepath.Rel(repo.state.Root, source)
	if err != nil {
		return nil, err
	}
	root, err := checkoutPath(repo, id)
	if err != nil {
		return nil, err
	}
	c := &Checkout{ID: id, Source: source, Dir: filepath.Join(root, prefix), source: repo, root: root}
	if prefix != "." {
		c.prefix = filepath.ToSlash(prefix) + "/"
	}
	return c, nil
}

func (c *Checkout) ref(name string) string { return refPrefix + c.ID + "/" + name }

func (c *Checkout) resolve(ctx context.Context, name string) string {
	hash, err := c.source.git(ctx, "rev-parse", "--verify", "--quiet", c.ref(name)+"^{commit}")
	if err != nil {
		return ""
	}
	return hash
}

func (c *Checkout) exists() bool {
	_, err := os.Stat(filepath.Join(c.root, ".git"))
	return err == nil
}

// Create writes the checkout: from the work collected before, or else from
// the current files of the source. resumed tells which. The checkout is in use
// until Collect or Discard.
func (c *Checkout) Create(ctx context.Context) (resumed bool, err error) {
	if err := c.lock(); err != nil {
		return false, err
	}
	defer func() {
		if err != nil {
			c.release()
		}
	}()
	if c.exists() {
		// A process that ended before it could collect left it behind.
		if _, err := c.collect(ctx); err != nil {
			return false, err
		}
	}
	start := c.resolve(ctx, "head")
	resumed = start != ""
	if !resumed {
		if start, err = c.source.snapshotCommit(ctx, c.source.state.Head, "Files when agent "+c.ID+" started"); err != nil {
			return false, fmt.Errorf("record the current files: %w", err)
		}
		if _, err := c.source.git(ctx, "update-ref", c.ref("base"), start); err != nil {
			return false, err
		}
	}
	if _, err := c.source.git(ctx, "worktree", "add", "--quiet", "--force", "--detach", c.root, start); err != nil {
		return false, errors.Join(err, c.remove())
	}
	if err := copyIncluded(ctx, c.source, c.root); err != nil {
		return false, errors.Join(err, c.remove())
	}
	if err := os.MkdirAll(c.Dir, 0o755); err != nil {
		return false, errors.Join(err, c.remove())
	}
	return resumed, nil
}

func (c *Checkout) lock() error {
	if c.unlock != nil {
		return ErrInUse
	}
	unlock, err := lockCheckout(c.root)
	c.unlock = unlock
	return err
}

func (c *Checkout) release() {
	if c.unlock != nil {
		c.unlock()
		c.unlock = nil
	}
}

// Collect records the files of the checkout and removes it. It returns nil
// when nothing changed. Ignored files are lost, as they would be in a commit.
func (c *Checkout) Collect(ctx context.Context) (*Pending, error) {
	defer c.release()
	return c.collect(ctx)
}

// Recover returns the collected work, after collecting a checkout that a
// process left behind when it ended. It fails while the checkout is in use.
func (c *Checkout) Recover(ctx context.Context) (*Pending, error) {
	if !c.exists() {
		return c.Pending(ctx)
	}
	if err := c.lock(); err != nil {
		return nil, err
	}
	return c.Collect(ctx)
}

func (c *Checkout) collect(ctx context.Context) (*Pending, error) {
	if !c.exists() {
		return c.Pending(ctx)
	}
	base := c.resolve(ctx, "base")
	if base == "" {
		return nil, fmt.Errorf("the start of agent %s's work is unknown; its files are in %s", c.ID, c.root)
	}
	checkout, err := openRepository(ctx, c.root)
	if err != nil {
		return nil, err
	}
	tree, err := checkout.snapshotTree(ctx)
	if err != nil {
		return nil, fmt.Errorf("collect the agent's files, which remain in %s: %w", c.root, err)
	}
	if err := c.record(ctx, base, tree); err != nil {
		return nil, err
	}
	pending, err := c.Pending(ctx)
	if err != nil {
		return nil, err
	}
	return pending, c.remove()
}

// record makes tree the collected result, or forgets the work if tree brings
// nothing beyond base.
func (c *Checkout) record(ctx context.Context, base, tree string) error {
	baseTree, err := c.source.git(ctx, "rev-parse", "--verify", base+"^{tree}")
	if err != nil {
		return err
	}
	if tree == baseTree {
		return c.forget(ctx)
	}
	head, err := c.source.commitTree(ctx, tree, base, "Changes by agent "+c.ID)
	if err != nil {
		return err
	}
	if _, err := c.source.git(ctx, "update-ref", c.ref("base"), base); err != nil {
		return err
	}
	_, err = c.source.git(ctx, "update-ref", c.ref("head"), head)
	return err
}

// Pending returns the collected work, or nil when there is none.
func (c *Checkout) Pending(ctx context.Context) (*Pending, error) {
	base, head := c.resolve(ctx, "base"), c.resolve(ctx, "head")
	if base == "" || head == "" {
		return nil, ctx.Err()
	}
	list, err := c.source.diffTrees(ctx, base, head)
	if err != nil {
		return nil, err
	}
	p := &Pending{Base: base, Head: head}
	for _, change := range list {
		path, ok := strings.CutPrefix(change.path, c.prefix)
		if !ok {
			p.Outside++
			continue
		}
		p.Changes = append(p.Changes, Change{Path: path, Status: change.status()})
	}
	return p, nil
}

// Discard drops the checkout and the collected work.
func (c *Checkout) Discard(ctx context.Context) error {
	if c.unlock == nil {
		if err := c.lock(); err != nil {
			return err
		}
	}
	defer c.release()
	return errors.Join(c.remove(), c.forget(ctx))
}

func (c *Checkout) forget(ctx context.Context) error {
	var errs []error
	for _, name := range []string{"head", "base"} {
		if c.resolve(ctx, name) != "" {
			_, err := c.source.git(ctx, "update-ref", "-d", c.ref(name))
			errs = append(errs, err)
		}
	}
	return errors.Join(errs...)
}

func (c *Checkout) remove() error { return removeCheckout(c.source, c.root) }

// removeCheckout deletes a checkout without looking at its contents, and Git's
// record of it. Pruning instead would also drop the records of the user's own
// worktrees whose disk is not mounted.
func removeCheckout(repo *repository, root string) error {
	record := ""
	if state, err := changes.ReadState(root); err == nil && state.Root == root && state.CommonDir == repo.state.CommonDir && state.Linked() {
		record = state.GitDir
	}
	if err := removeAll(root); err != nil {
		return fmt.Errorf("remove worktree: %w", err)
	}
	if record == "" {
		return nil
	}
	return os.RemoveAll(record)
}

// removeAll also deletes directories a build tool made read-only, such as
// Go's module cache.
func removeAll(root string) error {
	err := os.RemoveAll(root)
	if err == nil {
		return nil
	}
	_ = filepath.WalkDir(root, func(path string, d os.DirEntry, err error) error {
		if err == nil && d.IsDir() {
			_ = os.Chmod(path, 0o700)
		}
		return nil
	})
	return os.RemoveAll(root)
}
