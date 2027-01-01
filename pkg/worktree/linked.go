package worktree

import (
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/go-git/go-billy/v6/osfs"
	"github.com/go-git/go-git/v6/plumbing"
	"github.com/go-git/go-git/v6/storage/filesystem"
	linked "github.com/go-git/go-git/v6/x/plumbing/worktree"
)

// The manager must point at the common directory, even when the caller is
// itself in a linked worktree. A worktree's index and HEAD remain private.
func (r *repository) manager() (*linked.Worktree, func(), error) {
	// Reuse each bounded root throughout checkout. Opening the root for
	// every individual stat and file operation is expensive on large trees.
	root, err := os.OpenRoot(r.state.CommonDir)
	if err != nil {
		return nil, nil, err
	}
	fs, err := osfs.FromRoot(root)
	if err != nil {
		root.Close()
		return nil, nil, err
	}
	storage := filesystem.NewStorage(fs, nil)
	close := func() {
		_ = storage.Close()
		_ = root.Close()
	}
	manager, err := linked.New(storage)
	if err != nil {
		close()
		return nil, nil, err
	}
	return manager, close, nil
}

// Keep the comparison base with the checkout's own administrative files.
// It follows the session across restarts without changing tracked files or
// configuring an upstream that would affect push and pull.
const startFile = "wingman-start"

func readStart(gitDir string) (string, string) {
	path := filepath.Join(gitDir, startFile)
	if info, err := os.Lstat(path); err != nil || !info.Mode().IsRegular() || info.Size() > 4096 {
		return "", ""
	}
	data, err := os.ReadFile(path)
	hash, base, ok := strings.Cut(string(data), "\n")
	if err != nil || !ok || !plumbing.IsHash(hash) {
		return "", ""
	}
	if base != "" && plumbing.NewBranchReferenceName(base).Validate() != nil {
		base = ""
	}
	return base, hash
}

func (r *repository) addWorktree(ctx context.Context, root, commit, branch, base string) (err error) {
	if err := ctx.Err(); err != nil {
		return err
	}
	// go-git v6 beta reads at most 1024 bytes of the .git link when it
	// opens a new checkout. Never let it resolve a truncated metadata path.
	name := "wingman-" + rand.Text()
	if len("gitdir: "+filepath.Join(r.state.CommonDir, "worktrees", name)) > 1024 {
		return errors.New("repository path is too long for a linked worktree")
	}
	manager, close, err := r.manager()
	if err != nil {
		return err
	}
	defer close()
	if err := os.Mkdir(root, 0o755); err != nil {
		return err
	}
	// The internal metadata name is independent of the user-facing name.
	// Attach only after checkout, so no operation resets an existing branch.
	defer func() {
		if err != nil {
			err = errors.Join(err, removeAll(root))
			if !errors.Is(err, linked.ErrWorktreeAlreadyExists) {
				if cleanup := manager.Remove(name); cleanup != nil && !errors.Is(cleanup, linked.ErrWorktreeNotFound) {
					err = errors.Join(err, cleanup)
				}
			}
		}
	}()
	dir, err := os.OpenRoot(root)
	if err != nil {
		return err
	}
	defer dir.Close()
	wt, err := osfs.FromRoot(dir)
	if err != nil {
		return err
	}
	if err := manager.Add(wt, name, linked.WithCommit(plumbing.NewHash(commit)), linked.WithDetachedHead()); err != nil {
		return err
	}
	// go-git writes backslashes on Windows, where Git looks for "/.git".
	link := filepath.ToSlash(filepath.Join(root, ".git")) + "\n"
	if err := os.WriteFile(filepath.Join(r.state.CommonDir, "worktrees", name, "gitdir"), []byte(link), 0o644); err != nil {
		return err
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	if branch == "" {
		return nil
	}
	path := filepath.Join(r.state.CommonDir, "worktrees", name, startFile)
	if err := os.WriteFile(path, []byte(commit+"\n"+base), 0o600); err != nil {
		return err
	}
	repo, err := manager.Open(wt)
	if err != nil {
		return err
	}
	defer repo.Close()
	return repo.Storer.SetReference(plumbing.NewSymbolicReference(plumbing.HEAD, plumbing.NewBranchReferenceName(branch)))
}

func (r *repository) linkedDirs() ([]string, error) {
	manager, close, err := r.manager()
	if err != nil {
		return nil, err
	}
	defer close()
	names, err := manager.List()
	if err != nil {
		return nil, err
	}
	for i, name := range names {
		names[i] = filepath.Join(r.state.CommonDir, "worktrees", name)
	}
	return names, nil
}

func linkedPath(dir string) (string, error) {
	link, err := os.ReadFile(filepath.Join(dir, "gitdir"))
	if err != nil {
		return "", err
	}
	target := filepath.FromSlash(strings.TrimRight(string(link), "\r\n"))
	if !filepath.IsAbs(target) {
		target = filepath.Join(dir, target)
	}
	if filepath.Base(target) != ".git" {
		return "", fmt.Errorf("invalid gitdir in %s", dir)
	}
	return filepath.Dir(target), nil
}

func (r *repository) checkBranch(branch string) error {
	dirs, err := r.linkedDirs()
	if err != nil {
		return err
	}
	for _, dir := range append(dirs, r.state.CommonDir) {
		head, err := os.ReadFile(filepath.Join(dir, "HEAD"))
		if os.IsNotExist(err) {
			continue
		}
		if err != nil {
			return err
		}
		ref, symbolic := strings.CutPrefix(string(head), "ref:")
		if symbolic && strings.TrimSpace(ref) == "refs/heads/"+branch {
			return fmt.Errorf("branch %s is already checked out", branch)
		}
	}
	return nil
}

func (s *Session) create(ctx context.Context, base *string) (err error) {
	s.New, s.Branch = true, branchPrefix+s.Name
	if err := s.source.checkBranch(s.Branch); err != nil {
		return err
	}
	ref := "refs/heads/" + s.Branch
	start, err := s.source.hash(ref)
	if err != nil {
		return err
	}
	if start != "" && base != nil {
		return fmt.Errorf("branch %s already exists", s.Branch)
	}
	if start == "" {
		start = s.source.state.Head
		s.Base = s.source.state.Branch
		if base != nil && *base != "" {
			s.Base = *base
			branch := plumbing.NewBranchReferenceName(*base)
			if err := branch.Validate(); err != nil {
				return fmt.Errorf("invalid starting branch %q: %w", *base, err)
			}
			start, err = s.source.hash(branch.String())
			if err != nil {
				return err
			}
			if start == "" {
				return fmt.Errorf("local branch %q no longer exists", *base)
			}
		}
		if err := s.source.updateRefs(ctx, refEdit{ref, "", start}); err != nil {
			return err
		}
		defer func() {
			if err != nil {
				err = errors.Join(err, s.source.updateRefs(context.WithoutCancel(ctx), refEdit{ref, start, ""}))
			}
		}()
	}
	s.BaseHash = start
	if err := s.source.addWorktree(ctx, s.root, start, s.Branch, s.Base); err != nil {
		return err
	}
	if err := copyIncluded(ctx, s.source, s.root); err != nil {
		return errors.Join(err, removeCheckout(s.source, s.root))
	}
	if err := ensureDirectory(s.root, s.Dir); err != nil {
		return errors.Join(err, removeCheckout(s.source, s.root))
	}
	return nil
}
