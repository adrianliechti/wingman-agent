package changes

import (
	"context"
	"errors"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/adrianliechti/wingman-agent/pkg/vfs"
	"github.com/adrianliechti/wingman-agent/pkg/vfs/gitfs"

	"github.com/go-git/go-git/v6"
	"github.com/go-git/go-git/v6/plumbing"
	"github.com/go-git/go-git/v6/plumbing/object"
	"github.com/go-git/go-git/v6/storage/filesystem"
	linked "github.com/go-git/go-git/v6/x/plumbing/worktree"
)

// eachFS runs test in a directory of memory, and of the disk as a filesystem
// that go-git does not know.
func eachFS(t *testing.T, test func(t *testing.T, fsys vfs.FS, dir string)) {
	t.Run("memory", func(t *testing.T) {
		fsys, dir := vfs.NewMemory(), filepath.FromSlash("/work")
		if err := fsys.Mkdir(dir, 0o755); err != nil {
			t.Fatal(err)
		}
		test(t, fsys, dir)
	})
	t.Run("disk", func(t *testing.T) {
		dir, err := filepath.EvalSymlinks(t.TempDir())
		if err != nil {
			t.Fatal(err)
		}
		test(t, struct{ vfs.FS }{vfs.Host}, dir)
	})
}

func put(t *testing.T, fsys vfs.FS, name, content string) {
	t.Helper()
	if err := vfs.WriteFile(fsys, name, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

func commitIn(t *testing.T, repo *git.Repository, message string) string {
	t.Helper()
	worktree, err := repo.Worktree()
	if err != nil {
		t.Fatal(err)
	}
	if err := worktree.AddWithOptions(&git.AddOptions{All: true}); err != nil {
		t.Fatal(err)
	}
	hash, err := worktree.Commit(message, &git.CommitOptions{
		Author: &object.Signature{Name: "Test", Email: "test@example.com", When: time.Now()},
	})
	if err != nil {
		t.Fatal(err)
	}
	return hash.String()
}

func TestRepositoryInAnotherFilesystem(t *testing.T) {
	eachFS(t, func(t *testing.T, fsys vfs.FS, dir string) {
		ctx := context.Background()
		at := func(name string) string { return filepath.Join(dir, filepath.FromSlash(name)) }

		if _, err := OpenRepository(fsys, dir); !errors.Is(err, ErrNotGitRepository) {
			t.Errorf("open without a repository = %v", err)
		}
		repo, err := CreateRepository(fsys, dir)
		if err != nil {
			t.Fatal(err)
		}
		defer repo.Close()
		if state, err := ReadState(fsys, dir); err != nil || state.Branch != "main" || state.Head != "" {
			t.Errorf("new repository = %+v, %v", state, err)
		}
		put(t, fsys, at("kept"), "kept\n")
		put(t, fsys, at("sub/changed"), "one\ntwo\n")
		put(t, fsys, at("sub/deleted"), "gone\n")
		first := commitIn(t, repo, "first")
		put(t, fsys, at("second"), "second\n")
		second := commitIn(t, repo, "second")

		state, err := ReadState(fsys, at("sub"))
		if err != nil || state.Root != dir || state.Branch != "main" || state.Head != second {
			t.Errorf("state = %+v, %v", state, err)
		}
		move, err := DescribeMove(ctx, fsys, dir, first, second)
		if err != nil || !move.Forward || move.Added != 1 || !slices.Equal(move.Files, []string{"second"}) {
			t.Errorf("move = %+v, %v", move, err)
		}

		if stamp := Stamp(fsys, dir); stamp == "" || stamp != Stamp(fsys, at("sub")) {
			t.Errorf("stamp = %q", stamp)
		}

		manager := New(fsys, at("sub"))
		defer manager.Close()
		if diffs, err := manager.Diffs(ctx); err != nil || len(diffs) != 0 {
			t.Errorf("clean checkout = %+v, %v", diffs, err)
		}
		put(t, fsys, at("sub/changed"), "one\n2\n")
		put(t, fsys, at("sub/added"), "new\n")
		put(t, fsys, at("outside"), "not in the workspace\n")
		if err := fsys.Remove(at("sub/deleted")); err != nil {
			t.Fatal(err)
		}
		diffs, err := manager.Diffs(ctx)
		if err != nil {
			t.Fatal(err)
		}
		status := map[string]FileStatus{}
		for _, diff := range diffs {
			status[diff.Path] = diff.Status
		}
		if len(status) != 3 || status["changed"] != StatusModified || status["added"] != StatusAdded || status["deleted"] != StatusDeleted {
			t.Errorf("changes = %v", status)
		}
		diff, err := manager.Diff(ctx, "changed", DiffCombined)
		if err != nil || !strings.Contains(diff.Patch, "-two\n+2\n") {
			t.Errorf("diff = %q, %v", diff.Patch, err)
		}
		for _, name := range []string{"changed", "added", "deleted"} {
			if err := manager.Revert(ctx, name); err != nil {
				t.Errorf("revert %s: %v", name, err)
			}
		}
		if diffs, err := manager.Diffs(ctx); err != nil || len(diffs) != 0 {
			t.Errorf("after reverting = %+v, %v", diffs, err)
		}
		if data, err := vfs.ReadFile(fsys, at("sub/changed")); err != nil || string(data) != "one\ntwo\n" {
			t.Errorf("reverted file = %q, %v", data, err)
		}
	})
}

func TestLinkedWorktreeInAnotherFilesystem(t *testing.T) {
	eachFS(t, func(t *testing.T, fsys vfs.FS, dir string) {
		main, other := filepath.Join(dir, "main"), filepath.Join(dir, "other")
		for _, name := range []string{main, other} {
			if err := fsys.Mkdir(name, 0o755); err != nil {
				t.Fatal(err)
			}
		}
		repo, err := CreateRepository(fsys, main)
		if err != nil {
			t.Fatal(err)
		}
		defer repo.Close()
		put(t, fsys, filepath.Join(main, "file"), "first\n")
		first := commitIn(t, repo, "first")

		root, err := vfs.FromFS(fsys, other)
		if err != nil {
			t.Fatal(err)
		}
		defer root.Close()
		manager, err := linked.New(repo.Storer.(*filesystem.Storage))
		if err != nil {
			t.Fatal(err)
		}
		if err := manager.Add(gitfs.New(root), "other"); err != nil {
			t.Fatal(err)
		}

		state, err := ReadState(fsys, other)
		if err != nil || !state.Linked() || state.MainRoot() != main || state.Branch != "other" || state.Head != first {
			t.Errorf("state = %+v, %v", state, err)
		}
		checkout, err := OpenRepository(fsys, other)
		if err != nil {
			t.Fatal(err)
		}
		defer checkout.Close()
		put(t, fsys, filepath.Join(other, "file"), "second\n")
		second := commitIn(t, checkout, "second")

		// The commit is in the shared objects and leaves the main checkout alone.
		if _, err := repo.CommitObject(plumbing.NewHash(second)); err != nil {
			t.Errorf("commit of the worktree: %v", err)
		}
		if state, err := ReadState(fsys, main); err != nil || state.Head != first {
			t.Errorf("main checkout = %+v, %v", state, err)
		}
		if data, err := vfs.ReadFile(fsys, filepath.Join(main, "file")); err != nil || string(data) != "first\n" {
			t.Errorf("main file = %q, %v", data, err)
		}
	})
}

// What the adapter writes is a repository for go-git itself too.
func TestRepositoryIsPortable(t *testing.T) {
	dir := t.TempDir()
	repo, err := CreateRepository(struct{ vfs.FS }{vfs.Host}, dir)
	if err != nil {
		t.Fatal(err)
	}
	put(t, vfs.Host, filepath.Join(dir, "file"), "content\n")
	head := commitIn(t, repo, "first")
	if err := repo.Close(); err != nil {
		t.Fatal(err)
	}

	plain, err := git.PlainOpen(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer plain.Close()
	worktree, err := plain.Worktree()
	if err != nil {
		t.Fatal(err)
	}
	if status, err := worktree.Status(); err != nil || !status.IsClean() {
		t.Errorf("status = %v, %v", status, err)
	}
	if ref, err := plain.Head(); err != nil || ref.Hash().String() != head || ref.Name().Short() != "main" {
		t.Errorf("head = %v, %v", ref, err)
	}
}
