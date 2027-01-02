package changes

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/adrianliechti/wingman-agent/pkg/vfs"

	"github.com/go-git/go-git/v6/plumbing"
	"github.com/go-git/go-git/v6/plumbing/object"
)

// SnapshotEmail marks commits that only keep the files of a worktree, which
// Wingman refers to outside of branches and tags.
const SnapshotEmail = "wingman@localhost"

// State is where a checkout stands: what HEAD names and which operation Git
// has under way. It is read from a few small files, without the object store
// or the index, so callers can poll it.
type State struct {
	Root      string // Top directory of this checkout.
	GitDir    string // Metadata of this checkout.
	CommonDir string // Metadata all linked worktrees share.

	Branch    string // Empty while HEAD is detached.
	Head      string // Commit hash, empty before the first commit.
	Operation string // merge, rebase, cherry-pick, revert or bisect.
	Rebasing  string // Branch a rebase will move, while HEAD is detached.
}

// Linked reports whether the checkout is a linked worktree of another one.
func (s State) Linked() bool { return s.GitDir != s.CommonDir }

// MainRoot is the checkout that owns a linked worktree, or empty when the
// repository is bare or keeps its metadata elsewhere.
func (s State) MainRoot() string {
	if filepath.Base(s.CommonDir) != ".git" {
		return ""
	}
	return filepath.Dir(s.CommonDir)
}

// Same compares what HEAD names and the operation under way.
func (s State) Same(other State) bool {
	return s.Branch == other.Branch && s.Head == other.Head && s.Operation == other.Operation
}

// ReadState reads the state of the checkout that contains dir.
func ReadState(fsys vfs.FS, dir string) (State, error) {
	s, err := findCheckout(fsys, dir)
	if err != nil {
		return State{}, err
	}
	head, err := vfs.ReadFile(fsys, filepath.Join(s.GitDir, "HEAD"))
	if err != nil {
		return State{}, fmt.Errorf("read Git HEAD: %w", err)
	}
	value := strings.TrimSpace(string(head))
	name, symbolic := strings.CutPrefix(value, "ref:")
	if symbolic {
		name = strings.TrimSpace(name)
		if name == "refs/heads/.invalid" {
			return State{}, errors.New("the repository's reference format is not supported")
		}
		s.Branch = strings.TrimPrefix(name, "refs/heads/")
		if s.Head, err = readReference(fsys, s, name, 0); err != nil {
			return State{}, err
		}
	} else if plumbing.IsHash(value) {
		s.Head = value
	} else {
		return State{}, fmt.Errorf("read Git HEAD: unexpected content")
	}
	s.Operation, s.Rebasing = readOperation(fsys, s.GitDir)
	return s, nil
}

// Stamp changes when HEAD, the current branch, the index or fetched references
// do. It is empty outside a repository.
func Stamp(fsys vfs.FS, dir string) string {
	s, err := ReadState(fsys, dir)
	if err != nil {
		return ""
	}
	parts := []string{s.GitDir, s.Branch, s.Head, s.Operation}
	files := []string{
		filepath.Join(s.GitDir, "index"),
		filepath.Join(s.GitDir, "FETCH_HEAD"),
		filepath.Join(s.CommonDir, "packed-refs"),
		filepath.Join(s.CommonDir, "config"),
	}
	if s.Branch != "" {
		// A push or fetch moves the remote-tracking branch.
		dir := filepath.Join(s.CommonDir, "refs", "remotes")
		remotes, _ := vfs.ReadDir(fsys, dir)
		for _, remote := range remotes {
			files = append(files, filepath.Join(dir, remote.Name(), filepath.FromSlash(s.Branch)))
		}
	}
	for _, file := range files {
		if info, err := fsys.Stat(file); err == nil {
			parts = append(parts, fmt.Sprintf("%s %d %d", file, info.Size(), info.ModTime().UnixNano()))
		}
	}
	return strings.Join(parts, "\n")
}

func findCheckout(fsys vfs.FS, dir string) (State, error) {
	if vfs.IsHost(fsys) {
		absolute, err := filepath.Abs(dir)
		if err != nil {
			return State{}, err
		}
		dir = absolute
		if resolved, err := filepath.EvalSymlinks(dir); err == nil {
			dir = resolved
		}
	} else if resolved, err := vfs.EvalSymlinks(fsys, dir); err == nil {
		dir = resolved
	}
	for root := dir; ; root = filepath.Dir(root) {
		dotGit := filepath.Join(root, ".git")
		if info, err := fsys.Stat(dotGit); err == nil {
			s := State{Root: root, GitDir: dotGit, CommonDir: dotGit}
			if info.IsDir() {
				if _, err := fsys.Stat(filepath.Join(dotGit, "HEAD")); err != nil {
					return State{}, ErrNotGitRepository
				}
				return s, nil
			}
			data, err := vfs.ReadFile(fsys, dotGit)
			if err != nil {
				return State{}, err
			}
			target, ok := strings.CutPrefix(strings.TrimSpace(string(data)), "gitdir:")
			if !ok {
				return State{}, ErrNotGitRepository
			}
			s.GitDir = absoluteFrom(root, target)
			s.CommonDir = s.GitDir
			if data, err := vfs.ReadFile(fsys, filepath.Join(s.GitDir, "commondir")); err == nil {
				s.CommonDir = absoluteFrom(s.GitDir, string(data))
			}
			return s, nil
		}
		if root == filepath.Dir(root) {
			return State{}, ErrNotGitRepository
		}
	}
}

func absoluteFrom(base, path string) string {
	path = strings.TrimSpace(path)
	if !filepath.IsAbs(path) {
		path = filepath.Join(base, path)
	}
	return filepath.Clean(path)
}

// readReference returns the hash of name, or "" for a branch without commits.
func readReference(fsys vfs.FS, s State, name string, depth int) (string, error) {
	if depth > 5 || !filepath.IsLocal(filepath.FromSlash(name)) {
		return "", fmt.Errorf("read Git reference %s", name)
	}
	for _, dir := range slices.Compact([]string{s.GitDir, s.CommonDir}) {
		data, err := vfs.ReadFile(fsys, filepath.Join(dir, filepath.FromSlash(name)))
		if err != nil {
			continue
		}
		value := strings.TrimSpace(string(data))
		if target, ok := strings.CutPrefix(value, "ref:"); ok {
			return readReference(fsys, s, strings.TrimSpace(target), depth+1)
		}
		if !plumbing.IsHash(value) {
			return "", fmt.Errorf("read Git reference %s: unexpected content", name)
		}
		return value, nil
	}
	file, err := fsys.OpenFile(filepath.Join(s.CommonDir, "packed-refs"), os.O_RDONLY, 0)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return "", nil
		}
		return "", err
	}
	defer file.Close()
	scanner := bufio.NewScanner(file)
	for scanner.Scan() {
		if hash, ref, ok := strings.Cut(scanner.Text(), " "); ok && ref == name && plumbing.IsHash(hash) {
			return hash, nil
		}
	}
	return "", scanner.Err()
}

func readOperation(fsys vfs.FS, gitDir string) (operation, branch string) {
	exists := func(name string) bool {
		_, err := fsys.Stat(filepath.Join(gitDir, name))
		return err == nil
	}
	for _, dir := range []string{"rebase-merge", "rebase-apply"} {
		if exists(dir) {
			name, _ := vfs.ReadFile(fsys, filepath.Join(gitDir, dir, "head-name"))
			branch, _ := strings.CutPrefix(strings.TrimSpace(string(name)), "refs/heads/")
			return "rebase", branch
		}
	}
	for _, marker := range []struct{ file, operation string }{
		{"MERGE_HEAD", "merge"},
		{"CHERRY_PICK_HEAD", "cherry-pick"},
		{"REVERT_HEAD", "revert"},
		{"BISECT_LOG", "bisect"},
	} {
		if exists(marker.file) {
			return marker.operation, ""
		}
	}
	return "", ""
}

const (
	// maxMoveHistory bounds how far back Move looks for the previous commit.
	maxMoveHistory = 2000
	maxMoveCommits = 10
)

// Move describes how HEAD got from one commit to another.
type Move struct {
	Commits []string // Newest first, as "hash subject", at most a few.
	Added   int      // Commits between the two; at least this many if More.
	More    bool     // The previous commit is further back than was searched.
	Forward bool     // The new commit contains the previous one.
	Files   []string // Paths that differ between the two commits, sorted.
}

// DescribeMove compares two commits of the checkout that contains dir.
func DescribeMove(ctx context.Context, fsys vfs.FS, dir, from, to string) (Move, error) {
	repo, err := OpenRepository(fsys, dir)
	if err != nil {
		return Move{}, err
	}
	defer repo.Close()
	head, err := repo.CommitObject(plumbing.NewHash(to))
	if err != nil {
		return Move{}, err
	}
	previous, err := repo.CommitObject(plumbing.NewHash(from))
	if err != nil {
		return Move{}, err
	}

	var move Move
	stop := errors.New("found")
	seen := 0
	walk := object.NewCommitIterCTime(head, nil, nil)
	defer walk.Close()
	err = walk.ForEach(func(c *object.Commit) error {
		if err := ctx.Err(); err != nil {
			return err
		}
		if c.Hash == previous.Hash {
			move.Forward = true
			return stop
		}
		if seen++; seen > maxMoveHistory {
			move.More = true
			return stop
		}
		if len(move.Commits) < maxMoveCommits {
			move.Commits = append(move.Commits, c.Hash.String()[:10]+" "+commitSummary(c.Message))
		}
		return nil
	})
	if err != nil && !errors.Is(err, stop) {
		return Move{}, err
	}
	if move.Forward {
		// Merged side branches older than the previous commit are not reached
		// before it; the count is then a lower bound that is still useful.
		move.Added = seen
	} else {
		move.Commits = nil
	}

	fromTree, err := previous.Tree()
	if err != nil {
		return Move{}, err
	}
	toTree, err := head.Tree()
	if err != nil {
		return Move{}, err
	}
	diff, err := object.DiffTreeWithOptions(ctx, fromTree, toTree, nil)
	if err != nil {
		return Move{}, err
	}
	for _, change := range diff {
		for _, name := range []string{change.From.Name, change.To.Name} {
			if name != "" {
				move.Files = append(move.Files, name)
			}
		}
	}
	slices.Sort(move.Files)
	move.Files = slices.Compact(move.Files)
	return move, nil
}
