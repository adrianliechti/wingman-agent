package worktree

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"strings"
	"time"

	"github.com/adrianliechti/wingman-agent/internal/filelock"
	"github.com/adrianliechti/wingman-agent/pkg/changes"
	"github.com/adrianliechti/wingman-agent/pkg/layout"
	"github.com/adrianliechti/wingman-agent/pkg/vfs"
	"github.com/go-git/go-git/v6"
	"github.com/go-git/go-git/v6/plumbing"
	"github.com/go-git/go-git/v6/plumbing/format/index"
	"github.com/go-git/go-git/v6/storage"
)

const branchPrefix = "wingman/"

// ErrInUse is returned for a checkout that a running session or agent uses.
var ErrInUse = errors.New("the worktree is in use")

// Worktree is one checkout below Wingman's state directory, or the collected
// work of an agent whose checkout is gone.
type Worktree struct {
	Name    string    `json:"name"`
	Path    string    `json:"path"`   // Top of the checkout, empty when it is gone.
	Branch  string    `json:"branch"` // Empty while HEAD is detached.
	Head    string    `json:"head"`
	Agent   bool      `json:"agent"` // Private checkout of an agent.
	InUse   bool      `json:"inUse"`
	Changes int       `json:"changes"` // Files with unsaved changes, or changed by the agent.
	Created time.Time `json:"created"`
}

var validName = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_-]{0,62}$`)

// Session is a checkout that a session works in. It is locked against
// removal until Close.
type Session struct {
	Name     string
	Branch   string
	Base     string // Local branch chosen for review, empty when created from a detached HEAD.
	BaseHash string // Original commit, also useful if that branch is deleted.
	Dir      string // Where the session works.
	New      bool

	source *repository
	root   string
	unlock func()
}

// SessionOrigin recognizes a managed path restored from a window or a saved
// session. The caller must still check the reciprocal links and acquire the
// session lock just as it would when opening the worktree by name.
func SessionOrigin(dir string) (source, name string, ok bool) {
	base, err := layout.WingmanPath("worktrees")
	if err != nil {
		return "", "", false
	}
	base, err = filepath.EvalSymlinks(base)
	if err != nil {
		return "", "", false
	}
	rel, err := filepath.Rel(base, dir)
	if err != nil || !filepath.IsLocal(rel) {
		return "", "", false
	}
	state, err := changes.ReadState(vfs.Host, dir)
	if err != nil || !state.Linked() || state.MainRoot() == "" || filepath.Dir(filepath.Dir(state.Root)) != base {
		return "", "", false
	}
	name = filepath.Base(filepath.Dir(state.Root))
	prefix, err := filepath.Rel(state.Root, dir)
	if err != nil || !filepath.IsLocal(prefix) || !validName.MatchString(name) {
		return "", "", false
	}
	return filepath.Join(state.MainRoot(), prefix), name, true
}

// OpenSession creates the named worktree of the repository that contains dir,
// on a branch of its own that starts at HEAD, or reopens it. An empty name
// creates one with a generated name.
func OpenSession(ctx context.Context, dir, name string) (*Session, error) {
	return openSession(ctx, dir, name, nil)
}

// CreateSession starts a fresh checkout from a local branch (or HEAD when
// base is empty). A new conversation must never silently reuse someone's
// existing branch or worktree, even if it appeared after the user chose a name.
func CreateSession(ctx context.Context, dir, name, base string) (*Session, error) {
	return openSession(ctx, dir, name, &base)
}

func openSession(ctx context.Context, dir, name string, base *string) (*Session, error) {
	if name == "" {
		random := make([]byte, 4)
		_, _ = rand.Read(random)
		name = hex.EncodeToString(random)
	} else if !validName.MatchString(name) {
		return nil, fmt.Errorf("invalid worktree name %q; use letters, digits, - and _", name)
	}
	c, err := Open(ctx, dir, name)
	if err != nil {
		return nil, err
	}
	unlock, err := lockCheckout(c.root)
	if err != nil {
		c.Close()
		return nil, fmt.Errorf("worktree %s: %w", name, err)
	}
	s := &Session{Name: name, Dir: c.Dir, source: c.source, root: c.root, unlock: unlock}
	if err := s.open(ctx, base); err != nil {
		s.Release()
		return nil, err
	}
	return s, nil
}

func (r *repository) checkSessionName(ctx context.Context, name string) error {
	for _, kind := range []string{"base", "head"} {
		hash, err := r.hash(refPrefix + name + "/" + kind)
		if err != nil {
			return err
		}
		if hash != "" {
			return fmt.Errorf("%s is reserved for an agent's changes", name)
		}
	}
	return ctx.Err()
}

// sessionRepository verifies the on-disk checkout, even if a window of the
// same name is already open. Repositories can share a directory basename.
func (c *Checkout) sessionRepository(ctx context.Context) (*repository, error) {
	if err := c.source.checkSessionName(ctx, c.ID); err != nil {
		return nil, err
	}
	other, err := openRepository(ctx, c.root)
	if err != nil {
		return nil, err
	}
	if other.state.Root == c.source.state.Root || !c.source.owns(c.root, other.state) {
		other.repo.Close()
		return nil, errors.New("select another named worktree of this repository")
	}
	return other, nil
}

// CheckSession verifies an existing managed workspace before reusing it.
func (c *Checkout) CheckSession(ctx context.Context) error {
	other, err := c.sessionRepository(ctx)
	if err != nil {
		return err
	}
	defer other.repo.Close()
	if resolved, err := filepath.EvalSymlinks(c.Dir); err != nil || resolved != c.Dir {
		return fmt.Errorf("worktree directory changed: %s", c.Dir)
	}
	return nil
}

// CheckRemoval lets a host refuse to close a dirty workspace. Remove checks
// again under the checkout lock after the host releases its session.
func (c *Checkout) CheckRemoval(ctx context.Context) error {
	other, err := c.sessionRepository(ctx)
	if err != nil {
		return err
	}
	defer other.repo.Close()
	return other.checkRemoval(ctx, c.ID)
}

func (s *Session) open(ctx context.Context, base *string) error {
	if err := s.source.checkSessionName(ctx, s.Name); err != nil {
		return err
	}
	if _, err := os.Stat(filepath.Join(s.root, ".git")); err == nil {
		if base != nil {
			return fmt.Errorf("worktree %s already exists", s.Name)
		}
		existing, err := openRepository(ctx, s.root)
		if err != nil {
			return err
		}
		defer existing.repo.Close()
		if !s.source.owns(s.root, existing.state) {
			return fmt.Errorf("worktree %s does not belong to this repository", s.Name)
		}
		s.Branch = existing.state.Branch
		s.Base, s.BaseHash = readStart(existing.state.GitDir)
		return ensureDirectory(s.root, s.Dir)
	} else if !os.IsNotExist(err) {
		return err
	}
	return s.create(ctx, base)
}

// A subdirectory can be a link in another branch. Keep the workspace in the
// same location inside the worktree, even if it does not exist there yet.
func ensureDirectory(root, path string) error {
	dir, err := os.OpenRoot(root)
	if err != nil {
		return err
	}
	defer dir.Close()
	rel, err := filepath.Rel(root, path)
	if err != nil {
		return err
	}
	if err := dir.MkdirAll(rel, 0o755); err != nil {
		return err
	}
	if resolved, err := filepath.EvalSymlinks(path); err != nil || resolved != path {
		return fmt.Errorf("worktree directory is a symbolic link: %s", path)
	}
	return nil
}

// Release unlocks a worktree that should remain available for later sessions.
// Web projects use it on close because users explicitly manage their lifetime.
func (s *Session) Release() {
	if s.unlock != nil {
		s.source.repo.Close()
		s.unlock()
		s.unlock = nil
	}
}

// SourceChanges counts uncommitted files of the checkout the session was
// opened from, which a new worktree does not have.
func (s *Session) SourceChanges(ctx context.Context) int {
	count, _ := s.source.dirty(ctx, false)
	return count
}

// Close ends the use of the worktree. One that holds no work is removed.
func (s *Session) Close(ctx context.Context) (removed bool, err error) {
	defer s.Release()
	checkout, err := openRepository(ctx, s.root)
	if err != nil {
		return false, err
	}
	defer checkout.repo.Close()
	reason, err := checkout.unsaved(ctx)
	if err != nil || reason != "" {
		return false, err
	}
	// Commits are work too, though the branch would keep them.
	if merged, err := s.source.mergedElsewhere(ctx, checkout.state.Head, checkout.state.Branch); err != nil || !merged {
		return false, err
	}
	return true, s.source.removeSession(ctx, s.root, checkout.state.Branch, checkout.state.Head)
}

// List returns the worktrees Wingman manages for the repository that contains
// dir, newest first.
func List(ctx context.Context, dir string) ([]Worktree, error) {
	repo, err := openRepository(ctx, dir)
	if err != nil {
		return nil, err
	}
	defer repo.repo.Close()
	base, err := layout.WingmanPath("worktrees")
	if err != nil {
		return nil, err
	}
	if resolved, err := filepath.EvalSymlinks(base); err == nil {
		base = resolved
	}
	agents, err := repo.agentRefs(ctx)
	if err != nil {
		return nil, err
	}
	dirs, err := repo.linkedDirs()
	if err != nil {
		return nil, err
	}
	list := []Worktree{}
	for _, dir := range dirs {
		path, err := linkedPath(dir)
		if err != nil {
			continue
		}
		item := Worktree{Path: path}
		rel, err := filepath.Rel(base, item.Path)
		if item.Path == "" || err != nil || strings.HasPrefix(rel, "..") {
			continue
		}
		info, err := os.Stat(filepath.Join(item.Path, ".git"))
		if err != nil {
			continue
		}
		item.Name = filepath.Dir(rel)
		if !validName.MatchString(item.Name) {
			continue
		}
		expected, err := checkoutPath(repo, item.Name)
		if err != nil || expected != item.Path {
			continue
		}
		checkout, err := openRepository(ctx, item.Path)
		if err != nil {
			continue
		}
		if !repo.owns(item.Path, checkout.state) || checkout.state.GitDir != dir {
			checkout.repo.Close()
			continue
		}
		item.Head, item.Branch = checkout.state.Head, checkout.state.Branch
		item.Created = info.ModTime()
		item.InUse = checkoutLocked(item.Path)
		item.Changes, _ = checkout.dirty(ctx, false)
		checkout.repo.Close()
		if _, ok := agents[item.Name]; ok {
			item.Agent = true
			delete(agents, item.Name)
		}
		list = append(list, item)
	}
	for name, agent := range agents {
		if agent.Head == "" {
			continue
		}
		item := Worktree{Name: name, Head: agent.Head, Agent: true}
		if root, err := checkoutPath(repo, name); err == nil {
			item.InUse = checkoutLocked(root)
		}
		if head, err := repo.repo.CommitObject(plumbing.NewHash(agent.Head)); err == nil {
			item.Created = head.Committer.When
		}
		if delta, err := repo.diffTrees(ctx, agent.Base, agent.Head); err == nil {
			item.Changes = len(delta)
		}
		list = append(list, item)
	}
	slices.SortFunc(list, func(a, b Worktree) int {
		if byAge := b.Created.Compare(a.Created); byAge != 0 {
			return byAge
		}
		return strings.Compare(a.Name, b.Name)
	})
	return list, nil
}

// Remove deletes a worktree of the repository that contains dir. Without
// force it refuses to lose anything: uncommitted files, commits that nothing
// else holds, or changes of an agent that were not applied.
func Remove(ctx context.Context, dir, name string, force bool) error {
	list, err := List(ctx, dir)
	if err != nil {
		return err
	}
	index := slices.IndexFunc(list, func(w Worktree) bool { return w.Name == name })
	if index < 0 {
		return fmt.Errorf("no worktree named %s", name)
	}
	repo, err := openRepository(ctx, dir)
	if err != nil {
		return err
	}
	defer repo.repo.Close()
	item := list[index]
	if repo.state.Root == item.Path {
		return errors.New("this is the current worktree. Run the command from another checkout")
	}
	if item.Agent {
		agent, err := Open(ctx, dir, name)
		if err != nil {
			return err
		}
		defer agent.Close()
		if err := agent.lock(); err != nil {
			return err
		}
		if !force {
			return fmt.Errorf("agent %s has work that was not applied. Review it first or use --force to lose it", name)
		}
		return agent.Discard(ctx)
	}
	unlock, err := lockCheckout(item.Path)
	if err != nil {
		return err
	}
	defer unlock()
	checkout, err := openRepository(ctx, item.Path)
	if err != nil {
		return err
	}
	defer checkout.repo.Close()
	if !force {
		if err := checkout.checkRemoval(ctx, name); err != nil {
			return err
		}
	}
	return repo.removeSession(ctx, item.Path, checkout.state.Branch, checkout.state.Head)
}

func (r *repository) checkRemoval(ctx context.Context, name string) error {
	reason, err := r.unsaved(ctx)
	if err != nil {
		return err
	}
	if reason != "" {
		return fmt.Errorf("worktree %s has %s. Use --force to lose them", name, reason)
	}
	return nil
}

// removeSession deletes the checkout, and its branch when that was made for
// it and holds nothing of its own.
func (r *repository) removeSession(ctx context.Context, root, branch, head string) error {
	merged, err := r.mergedElsewhere(ctx, head, branch)
	if err != nil {
		return err
	}
	if err := removeCheckout(r, root); err != nil {
		return err
	}
	name := filepath.Base(filepath.Dir(root))
	if merged && branch == branchPrefix+name && r.checkBranch(branch) == nil {
		err = r.updateRefs(ctx, refEdit{"refs/heads/" + branch, head, ""})
	}
	return err
}

// A status summary can trust cached size and mtime, but deleting a checkout
// cannot. An unknown index timestamp makes go-git hash the actual files.
// Use a private index view so this check never writes the user's index.
type verifyContents struct{ storage.Storer }

func (s verifyContents) Index() (*index.Index, error) {
	idx, err := s.Storer.Index()
	if err != nil {
		return nil, err
	}
	view := *idx
	view.ModTime = time.Time{}
	return &view, nil
}

// dirty counts files with uncommitted changes, untracked ones included.
func (r *repository) dirty(ctx context.Context, verify bool) (int, error) {
	if err := ctx.Err(); err != nil {
		return 0, err
	}
	wt, err := r.repo.Worktree()
	if err != nil {
		return 0, err
	}
	if verify {
		view, err := git.Open(verifyContents{r.repo.Storer}, wt.Filesystem())
		if err != nil {
			return 0, err
		}
		defer view.Close()
		wt, err = view.Worktree()
		if err != nil {
			return 0, err
		}
	}
	status, err := wt.Status()
	return len(status), err
}

// unsaved names what removing this checkout would lose, or returns "".
func (r *repository) unsaved(ctx context.Context) (string, error) {
	if err := checkGitLock(r.state.GitDir); err != nil {
		return "", err
	}
	count, err := r.dirty(ctx, true)
	if err != nil {
		return "", err
	}
	if count > 0 {
		return "uncommitted changes", nil
	}
	if r.state.Operation != "" {
		return "a " + r.state.Operation + " in progress", nil
	}
	if r.state.Branch == "" {
		merged, err := r.mergedElsewhere(ctx, r.state.Head, "")
		if err != nil {
			return "", err
		}
		if !merged {
			return "commits that belong to no branch", nil
		}
	}
	return "", nil
}

// checkoutPath is where the checkout of the given name belongs. The last part
// is the repository's name, which tools and prompts show.
func checkoutPath(repo *repository, name string) (string, error) {
	base := filepath.Base(repo.state.Root)
	if main := repo.state.MainRoot(); main != "" {
		base = filepath.Base(main)
	}
	root, err := layout.WingmanPath("worktrees")
	if err != nil {
		return "", err
	}
	if err := os.MkdirAll(root, 0o755); err != nil {
		return "", err
	}
	// Git records the resolved path.
	if resolved, err := filepath.EvalSymlinks(root); err == nil {
		root = resolved
	}
	path := filepath.Join(root, name, base)
	for _, dir := range []string{filepath.Dir(path), path} {
		if info, err := os.Lstat(dir); err == nil && !info.IsDir() {
			return "", fmt.Errorf("expected a worktree directory at %s", dir)
		} else if err != nil && !os.IsNotExist(err) {
			return "", err
		}
	}
	return path, nil
}

func lockPath(root string) string { return filepath.Join(filepath.Dir(root), "lock") }

// lockCheckout marks a checkout as in use until unlock, or until the process
// ends in any way.
func lockCheckout(root string) (unlock func(), err error) {
	if err := os.MkdirAll(filepath.Dir(root), 0o755); err != nil {
		return nil, err
	}
	if info, err := os.Lstat(lockPath(root)); err == nil && !info.Mode().IsRegular() {
		return nil, fmt.Errorf("invalid worktree lock file at %s", lockPath(root))
	}
	file, err := os.OpenFile(lockPath(root), os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return nil, err
	}
	release, err := filelock.Lock(file, false)
	if err != nil {
		file.Close()
		return nil, ErrInUse
	}
	// An earlier holder may have removed its lock file between open and lock.
	// Do not proceed on an unlinked inode while a new holder owns the path.
	held, err := file.Stat()
	current, statErr := os.Stat(lockPath(root))
	if err != nil || statErr != nil || !os.SameFile(held, current) {
		release()
		file.Close()
		return nil, ErrInUse
	}
	return func() {
		_, err := os.Stat(root)
		drop := os.IsNotExist(err)
		// Windows does not delete open files. So it needs no lock to keep the
		// file of another process that opens it in between.
		late := runtime.GOOS == "windows"
		if drop && !late {
			dropLock(root)
		}
		release()
		file.Close()
		if drop && late {
			dropLock(root)
		}
	}, nil
}

func dropLock(root string) {
	_ = os.Remove(lockPath(root))
	_ = os.Remove(filepath.Dir(root)) // Only when nothing else is in there.
}

func checkoutLocked(root string) bool {
	file, err := os.Open(lockPath(root))
	if err != nil {
		return false
	}
	defer file.Close()
	release, err := filelock.Lock(file, false)
	if err != nil {
		return true
	}
	release()
	return false
}
