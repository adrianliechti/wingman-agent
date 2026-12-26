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
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/adrianliechti/wingman-agent/internal/filelock"
	"github.com/adrianliechti/wingman-agent/pkg/layout"
)

const branchPrefix = "wingman/"

// ErrInUse is returned for a checkout that a running session or agent uses.
var ErrInUse = errors.New("the worktree is in use")

// Worktree is one checkout below Wingman's state directory, or the collected
// work of an agent whose checkout is gone.
type Worktree struct {
	Name    string
	Path    string // Top of the checkout, empty when it is gone.
	Branch  string // Empty while HEAD is detached.
	Head    string
	Agent   bool // Private checkout of an agent.
	InUse   bool
	Changes int // Files with unsaved changes, or changed by the agent.
	Created time.Time
}

var validName = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_-]{0,62}$`)

// Session is a checkout that a session works in. It is locked against
// removal until Close.
type Session struct {
	Name   string
	Branch string
	Dir    string // Where the session works.
	New    bool

	source *repository
	root   string
	unlock func()
}

// OpenSession creates the named worktree of the repository that contains dir,
// on a branch of its own that starts at HEAD, or reopens it. An empty name
// creates one with a generated name.
func OpenSession(ctx context.Context, dir, name string) (*Session, error) {
	repo, err := openRepository(ctx, dir)
	if err != nil {
		return nil, err
	}
	if repo.state.Head == "" {
		return nil, errors.New("the repository has no commit yet; a worktree needs one")
	}
	if name == "" {
		random := make([]byte, 4)
		_, _ = rand.Read(random)
		name = hex.EncodeToString(random)
	} else if !validName.MatchString(name) {
		return nil, fmt.Errorf("invalid worktree name %q; use letters, digits, - and _", name)
	}
	if resolved, err := filepath.EvalSymlinks(dir); err == nil {
		dir = resolved
	}
	prefix, err := filepath.Rel(repo.state.Root, dir)
	if err != nil {
		return nil, err
	}
	root, err := checkoutPath(repo, name)
	if err != nil {
		return nil, err
	}
	unlock, err := lockCheckout(root)
	if err != nil {
		return nil, fmt.Errorf("worktree %s: %w", name, err)
	}
	s := &Session{Name: name, Dir: filepath.Join(root, prefix), source: repo, root: root, unlock: unlock}
	if err := s.open(ctx); err != nil {
		s.unlock()
		dropLock(root)
		return nil, err
	}
	return s, nil
}

func (s *Session) open(ctx context.Context) error {
	if _, err := os.Stat(filepath.Join(s.root, ".git")); err == nil {
		existing, err := openRepository(ctx, s.root)
		if err != nil {
			return err
		}
		if existing.state.CommonDir != s.source.state.CommonDir {
			return fmt.Errorf("worktree %s belongs to another repository", s.Name)
		}
		s.Branch = existing.state.Branch
		return os.MkdirAll(s.Dir, 0o755)
	}
	s.New, s.Branch = true, branchPrefix+s.Name
	args := []string{"worktree", "add", "--quiet"}
	if _, err := s.source.git(ctx, "rev-parse", "--verify", "--quiet", "refs/heads/"+s.Branch); err == nil {
		args = append(args, s.root, s.Branch)
	} else {
		args = append(args, "--no-track", "-b", s.Branch, s.root, s.source.state.Head)
	}
	if _, err := s.source.git(ctx, args...); err != nil {
		return err
	}
	err := copyIncluded(ctx, s.source, s.root)
	if err == nil {
		err = os.MkdirAll(s.Dir, 0o755)
	}
	if err != nil {
		return errors.Join(err, removeCheckout(s.source, s.root))
	}
	return nil
}

// SourceChanges counts uncommitted files of the checkout the session was
// opened from, which a new worktree does not have.
func (s *Session) SourceChanges(ctx context.Context) int {
	count, _ := s.source.dirty(ctx)
	return count
}

// Close ends the use of the worktree. One that holds no work is removed.
func (s *Session) Close(ctx context.Context) (removed bool, err error) {
	defer s.unlock()
	checkout, err := openRepository(ctx, s.root)
	if err != nil {
		return false, err
	}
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
	base, err := layout.WingmanPath("worktrees")
	if err != nil {
		return nil, err
	}
	if resolved, err := filepath.EvalSymlinks(base); err == nil {
		base = resolved
	}
	agents := map[string]*Worktree{}
	output, err := repo.git(ctx, "for-each-ref", "--format=%(refname) %(objectname) %(committerdate:unix)", refPrefix)
	if err != nil {
		return nil, err
	}
	for line := range strings.Lines(output) {
		fields := strings.Fields(line)
		if len(fields) != 3 {
			continue
		}
		id, name, ok := strings.Cut(strings.TrimPrefix(fields[0], refPrefix), "/")
		if !ok {
			continue
		}
		agent := agents[id]
		if agent == nil {
			agent = &Worktree{Name: id, Agent: true}
			agents[id] = agent
		}
		if seconds, err := strconv.ParseInt(fields[2], 10, 64); err == nil && (name == "head" || agent.Created.IsZero()) {
			agent.Created = time.Unix(seconds, 0)
		}
		if name == "head" {
			agent.Head = fields[1]
			if list, err := repo.diffTrees(ctx, refPrefix+id+"/base", fields[1]); err == nil {
				agent.Changes = len(list)
			}
		}
	}
	output, err = repo.git(ctx, "worktree", "list", "--porcelain")
	if err != nil {
		return nil, err
	}
	var list []Worktree
	for block := range strings.SplitSeq(output, "\n\n") {
		item := Worktree{}
		for line := range strings.Lines(block) {
			key, value, _ := strings.Cut(strings.TrimRight(line, "\r\n"), " ")
			switch key {
			case "worktree":
				item.Path = filepath.FromSlash(value)
			case "HEAD":
				item.Head = value
			case "branch":
				item.Branch = strings.TrimPrefix(value, "refs/heads/")
			}
		}
		rel, err := filepath.Rel(base, item.Path)
		if item.Path == "" || err != nil || strings.HasPrefix(rel, "..") {
			continue
		}
		info, err := os.Stat(filepath.Join(item.Path, ".git"))
		if err != nil {
			continue
		}
		item.Name = filepath.Dir(rel)
		item.Created = info.ModTime()
		item.InUse = checkoutLocked(item.Path)
		if checkout, err := openRepository(ctx, item.Path); err == nil {
			item.Changes, _ = checkout.dirty(ctx)
		}
		if agents[item.Name] != nil {
			item.Agent = true
			delete(agents, item.Name)
		}
		list = append(list, item)
	}
	for _, agent := range agents {
		if agent.Head != "" {
			list = append(list, *agent)
		}
	}
	slices.SortFunc(list, func(a, b Worktree) int { return b.Created.Compare(a.Created) })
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
	item := list[index]
	if item.Path != "" {
		if repo.state.Root == item.Path {
			return errors.New("this is the current worktree; run the command from another checkout")
		}
		unlock, err := lockCheckout(item.Path)
		if err != nil {
			return err
		}
		defer unlock()
	}
	if item.Agent {
		if !force && item.Changes > 0 {
			return fmt.Errorf("agent %s has changes to %d files that were not applied; use --force to lose them", name, item.Changes)
		}
		agent := &Checkout{ID: name, source: repo, root: item.Path}
		if item.Path == "" {
			return agent.forget(ctx)
		}
		return errors.Join(removeCheckout(repo, item.Path), agent.forget(ctx))
	}
	checkout, err := openRepository(ctx, item.Path)
	if err != nil {
		return err
	}
	if !force {
		reason, err := checkout.unsaved(ctx)
		if err != nil {
			return err
		}
		if reason != "" {
			return fmt.Errorf("worktree %s has %s; use --force to lose them", name, reason)
		}
	}
	return repo.removeSession(ctx, item.Path, checkout.state.Branch, checkout.state.Head)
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
	if merged && strings.HasPrefix(branch, branchPrefix) {
		_, err = r.git(ctx, "update-ref", "-d", "refs/heads/"+branch, head)
	}
	return err
}

// dirty counts files with uncommitted changes, untracked ones included.
func (r *repository) dirty(ctx context.Context) (int, error) {
	output, err := r.run(ctx, call{args: []string{"status", "--porcelain", "-z", "--no-renames", "--untracked-files=all", "--ignore-submodules=none"}})
	return strings.Count(string(output), "\x00"), err
}

// unsaved names what removing this checkout would lose, or returns "".
func (r *repository) unsaved(ctx context.Context) (string, error) {
	count, err := r.dirty(ctx)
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

// mergedElsewhere reports whether a branch or tag other than branch holds head.
func (r *repository) mergedElsewhere(ctx context.Context, head, branch string) (bool, error) {
	output, err := r.git(ctx, "for-each-ref", "--format=%(refname)", "--contains", head, "refs/heads", "refs/remotes", "refs/tags")
	if err != nil {
		return false, err
	}
	for name := range strings.Lines(output) {
		if name = strings.TrimSpace(name); name != "" && name != "refs/heads/"+branch {
			return true, nil
		}
	}
	return false, nil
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
	return filepath.Join(root, name, base), nil
}

func lockPath(root string) string { return filepath.Join(filepath.Dir(root), "lock") }

// lockCheckout marks a checkout as in use until unlock, or until the process
// ends in any way.
func lockCheckout(root string) (unlock func(), err error) {
	if err := os.MkdirAll(filepath.Dir(root), 0o755); err != nil {
		return nil, err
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
	return func() {
		release()
		file.Close()
		if _, err := os.Stat(root); os.IsNotExist(err) {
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
