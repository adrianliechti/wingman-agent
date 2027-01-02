package worktree

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/adrianliechti/wingman-agent/pkg/changes"
	"github.com/adrianliechti/wingman-agent/pkg/vfs"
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

	entries []treeChange // Scoped to this checkout, in the same order as Changes.
}

const refPrefix = "refs/wingman/agents/"

// Open names the private checkout of agent id for work in source, whether or
// not it exists now.
func Open(ctx context.Context, source, id string) (_ *Checkout, err error) {
	if !validName.MatchString(id) {
		return nil, fmt.Errorf("invalid worktree id %q", id)
	}
	source, err = filepath.Abs(source)
	if err != nil {
		return nil, err
	}
	repo, err := openRepository(ctx, source)
	if err != nil {
		return nil, err
	}
	defer func() {
		if err != nil {
			repo.repo.Close()
		}
	}()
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
	if !filepath.IsLocal(prefix) {
		return nil, fmt.Errorf("workspace is outside %s", repo.state.Root)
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

// Close releases local handles. Collect and Discard decide what happens to
// the files. An uncollected checkout can be recovered by the next owner.
func (c *Checkout) Close() error {
	c.release()
	return c.source.repo.Close()
}

func (c *Checkout) ref(name string) string { return refPrefix + c.ID + "/" + name }

func (c *Checkout) resolve(ctx context.Context, name string) string {
	if ctx.Err() != nil {
		return ""
	}
	hash, err := c.source.hash(c.ref(name))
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
	if _, err := os.Lstat(c.root); err == nil {
		return false, fmt.Errorf("the worktree directory %s already exists", c.root)
	} else if !os.IsNotExist(err) {
		return false, err
	}
	start, err := c.source.hash(c.ref("head"))
	if err != nil {
		return false, err
	}
	resumed = start != ""
	if !resumed {
		if start, err = c.source.snapshotCommit(ctx, c.source.state.Head, "Files when agent "+c.ID+" started"); err != nil {
			return false, fmt.Errorf("record the current files: %w", err)
		}
		if err := c.changeRefs(ctx, Pending{}, Pending{Base: start}); err != nil {
			return false, err
		}
	}
	created := false
	defer func() {
		if err == nil {
			return
		}
		// Failed setup has no work to collect. Only drop a base we
		// just created and only once its checkout has been removed.
		if created {
			if cleanup := c.remove(); cleanup != nil {
				err = errors.Join(err, cleanup)
				return
			}
		}
		if !resumed {
			err = errors.Join(err, c.changeRefs(context.WithoutCancel(ctx), Pending{Base: start}, Pending{}))
		}
	}()
	if err := c.source.addWorktree(ctx, c.root, start, "", ""); err != nil {
		return resumed, err
	}
	created = true
	if err := copyIncluded(ctx, c.source, c.root); err != nil {
		return resumed, err
	}
	return resumed, ensureDirectory(c.root, c.Dir)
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
	if c.unlock == nil {
		if err := c.lock(); err != nil {
			return nil, err
		}
	}
	defer c.release()
	return c.collect(ctx)
}

// Recover returns the collected work, after collecting a checkout that a
// process left behind when it ended. It fails while the checkout is in use.
func (c *Checkout) Recover(ctx context.Context) (*Pending, error) {
	if err := c.lock(); err != nil {
		return nil, err
	}
	return c.Collect(ctx)
}

func (c *Checkout) collect(ctx context.Context) (*Pending, error) {
	if !c.exists() {
		return c.Pending(ctx)
	}
	before, err := c.refs(ctx)
	if err != nil {
		return nil, err
	}
	if before.Base == "" {
		return nil, fmt.Errorf("the start of agent %s's work is unknown; its files are in %s", c.ID, c.root)
	}
	checkout, err := openRepository(ctx, c.root)
	if err != nil {
		return nil, err
	}
	defer checkout.repo.Close()
	if !c.source.owns(c.root, checkout.state) || checkout.state.Root == c.source.state.Root {
		return nil, fmt.Errorf("cannot collect %s as a private worktree of this repository", c.root)
	}
	if err := checkGitLock(checkout.state.GitDir); err != nil {
		return nil, err
	}
	// go-git publishes the index after checking out all files. If setup
	// was interrupted before that, absent paths are not agent deletions.
	if info, err := os.Lstat(filepath.Join(checkout.state.GitDir, "index")); err != nil || !info.Mode().IsRegular() || info.Size() == 0 {
		return nil, fmt.Errorf("cannot recover an incomplete worktree without a Git index. Files remain in %s", c.root)
	}
	tree, err := checkout.snapshotTree(ctx)
	if err != nil {
		return nil, fmt.Errorf("collect the agent's files, which remain in %s: %w", c.root, err)
	}
	if err := c.record(ctx, before, before.Base, tree); err != nil {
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
func (c *Checkout) record(ctx context.Context, before Pending, base, tree string) error {
	baseTree, err := c.source.commitTreeID(base)
	if err != nil {
		return err
	}
	if tree == baseTree {
		return c.changeRefs(ctx, before, Pending{})
	}
	head, err := c.source.commitTree(ctx, tree, base, "Changes by agent "+c.ID)
	if err != nil {
		return err
	}
	return c.changeRefs(ctx, before, Pending{Base: base, Head: head})
}

func (c *Checkout) refs(ctx context.Context) (Pending, error) {
	if err := ctx.Err(); err != nil {
		return Pending{}, err
	}
	base, err := c.source.hash(c.ref("base"))
	if err != nil {
		return Pending{}, err
	}
	head, err := c.source.hash(c.ref("head"))
	return Pending{Base: base, Head: head}, err
}

// Pending returns the collected work, or nil when there is none.
func (c *Checkout) Pending(ctx context.Context) (*Pending, error) {
	p, err := c.refs(ctx)
	if err != nil || p.Base == "" || p.Head == "" {
		return nil, err
	}
	return c.changes(ctx, p.Base, p.Head)
}

func (c *Checkout) changes(ctx context.Context, base, head string) (*Pending, error) {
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
		p.entries = append(p.entries, change)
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
	before, err := c.refs(ctx)
	if err != nil {
		return err
	}
	if c.exists() {
		if before.Base == "" {
			return fmt.Errorf("no private worktree named %s", c.ID)
		}
		if err := c.remove(); err != nil {
			return err
		}
	}
	return c.changeRefs(ctx, before, Pending{})
}

func (c *Checkout) remove() error { return removeCheckout(c.source, c.root) }

// A lock in the worktree's Git metadata is separate from the session lock.
// Respect it even if a caller allows discarding uncommitted changes.
func checkGitLock(gitDir string) error {
	if _, err := os.Lstat(filepath.Join(gitDir, "locked")); err == nil {
		return errors.New("the worktree is locked in Git")
	} else if !os.IsNotExist(err) {
		return err
	}
	return nil
}

// removeCheckout deletes a checkout without looking at its contents, and Git's
// record of it. Pruning instead would also drop the records of the user's own
// worktrees whose disk is not mounted.
func removeCheckout(repo *repository, root string) error {
	if _, err := os.Lstat(root); os.IsNotExist(err) {
		return nil
	}
	state, err := changes.ReadState(vfs.Host, root)
	if err != nil || state.Root == repo.state.Root || !repo.owns(root, state) {
		return fmt.Errorf("refusing to remove %s outside this repository's linked worktrees", root)
	}
	if err := checkGitLock(state.GitDir); err != nil {
		return err
	}
	if err := removeAll(root); err != nil {
		return fmt.Errorf("remove worktree: %w", err)
	}
	return os.RemoveAll(state.GitDir)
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
