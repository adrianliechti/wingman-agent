package changes

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/adrianliechti/wingman-agent/pkg/vfs"
	"github.com/adrianliechti/wingman-agent/pkg/vfs/gitfs"

	"github.com/go-git/go-git/v6"
	"github.com/go-git/go-git/v6/config"
	"github.com/go-git/go-git/v6/plumbing"
	"github.com/go-git/go-git/v6/plumbing/client"
	"github.com/go-git/go-git/v6/plumbing/object"
	"github.com/go-git/go-git/v6/plumbing/transport"
	"github.com/go-git/go-git/v6/storage/filesystem"
	linked "github.com/go-git/go-git/v6/x/plumbing/worktree"
)

// eachFS runs test in a directory of memory, and of the disk as a filesystem
// that go-git does not know.
func eachFS(t *testing.T, test func(t *testing.T, fsys vfs.System, dir string)) {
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
		test(t, struct{ vfs.System }{vfs.Host}, dir)
	})
}

func put(t *testing.T, fsys vfs.System, name, content string) {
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
	eachFS(t, func(t *testing.T, fsys vfs.System, dir string) {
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
	eachFS(t, func(t *testing.T, fsys vfs.System, dir string) {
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

		root, err := vfs.OpenRoot(fsys, other)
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
	repo, err := CreateRepository(struct{ vfs.System }{vfs.Host}, dir)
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

func TestVirtualRemoteDoesNotUseHostTransportsOrHelpers(t *testing.T) {
	files := vfs.NewMemory()
	dir := filepath.FromSlash("/project")
	if err := files.Mkdir(dir, 0755); err != nil {
		t.Fatal(err)
	}
	repo, err := CreateRepository(files, dir)
	if err != nil {
		t.Fatal(err)
	}
	defer repo.Close()
	for name, addresses := range map[string][]string{
		"local": {t.TempDir()},
		"file":  {"file:///repo"},
		"ssh":   {"git@example.org:repo"},
		"mixed": {"https://example.org/repo", "file:///elsewhere"},
		"web":   {"https://example.org/repo"},
	} {
		if _, err := repo.CreateRemote(&config.RemoteConfig{Name: name, URLs: addresses}); err != nil {
			t.Fatal(err)
		}
	}
	manager := New(files, dir)
	defer manager.Close()
	if err := manager.ready(); err != nil {
		t.Fatal(err)
	}
	for _, remote := range []string{"local", "file", "ssh", "mixed"} {
		err := manager.withLogin(t.Context(), remote, func([]client.Option) error {
			t.Fatalf("used native transport for %q", remote)
			return nil
		})
		if !errors.Is(err, errors.ErrUnsupported) {
			t.Errorf("%s: %v", remote, err)
		}
	}
	cfg := filepath.Join(t.TempDir(), "gitconfig")
	if err := os.WriteFile(cfg, []byte("[credential]\n helper = !echo username=fixture && echo password=fixture\n"), 0600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("GIT_CONFIG_GLOBAL", cfg)
	t.Setenv("GIT_CONFIG_NOSYSTEM", "1")
	calls := 0
	err = manager.withLogin(t.Context(), "web", func(opts []client.Option) error {
		calls++
		if len(opts) > 0 {
			t.Error("inherited host credentials")
		}
		return transport.ErrAuthenticationRequired
	})
	if calls != 1 || !errors.Is(err, transport.ErrAuthenticationRequired) {
		t.Fatalf("HTTP attempts %d, error %v", calls, err)
	}
}

func TestVirtualCommitUsesOnlyRepositorySettings(t *testing.T) {
	global := filepath.Join(t.TempDir(), "gitconfig")
	if err := os.WriteFile(global, []byte("[user]\n name = Host\n email = host@example.org\n[commit]\n gpgSign = true\n"), 0600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("GIT_CONFIG_GLOBAL", global)
	t.Setenv("GIT_CONFIG_NOSYSTEM", "1")
	files := vfs.NewMemory()
	dir := filepath.FromSlash("/repo")
	if err := files.Mkdir(dir, 0755); err != nil {
		t.Fatal(err)
	}
	repo, err := CreateRepository(files, dir)
	if err != nil {
		t.Fatal(err)
	}
	defer repo.Close()
	m := New(files, dir)
	defer m.Close()
	ctx := t.Context()
	stage := func(text string) {
		t.Helper()
		put(t, files, filepath.Join(dir, "nested", "test.txt"), text)
		if err := m.Stage(ctx, []string{"nested/test.txt"}); err != nil {
			t.Fatal(err)
		}
	}
	stage("one")
	if _, err := m.Commit(ctx, "no user"); !errors.Is(err, git.ErrMissingAuthor) {
		t.Fatalf("unconfigured author: %v", err)
	}
	cfg, err := repo.Config()
	if err != nil {
		t.Fatal(err)
	}
	cfg.User.Name, cfg.User.Email = "Local", "local@example.org"
	if err := repo.SetConfig(cfg); err != nil {
		t.Fatal(err)
	}
	var previous plumbing.Hash
	for _, text := range []string{"one", "two"} {
		if text == "two" {
			stage(text)
		}
		if _, err := m.Commit(ctx, text); err != nil {
			t.Fatal(err)
		}
		ref, err := repo.Head()
		if err != nil {
			t.Fatal(err)
		}
		commit, err := repo.CommitObject(ref.Hash())
		if err != nil {
			t.Fatal(err)
		}
		if commit.Author.Name != "Local" || commit.Committer.Email != "local@example.org" || commit.Message != text {
			t.Fatalf("commit: %+v", commit)
		}
		if text == "two" && (len(commit.ParentHashes) != 1 || commit.ParentHashes[0] != previous) {
			t.Fatalf("parent: %v", commit.ParentHashes)
		}
		previous = ref.Hash()
		file, err := commit.File("nested/test.txt")
		if err != nil {
			t.Fatal(err)
		}
		if got, err := file.Contents(); err != nil || got != text {
			t.Fatalf("contents: %q, %v", got, err)
		}
		if _, err := m.Commit(ctx, "no changes"); !errors.Is(err, git.ErrEmptyCommit) {
			t.Fatalf("empty commit: %v", err)
		}
	}
}
