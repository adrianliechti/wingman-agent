package changes

import (
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/adrianliechti/wingman-agent/internal/testenv"
	"github.com/adrianliechti/wingman-agent/pkg/vfs"
)

func commitFile(t *testing.T, dir, name, content, message string) string {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(filepath.Join(dir, name)), 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, name), []byte(content), 0644); err != nil {
		t.Fatal(err)
	}
	testenv.Git(t, dir, "add", "-A")
	testenv.Git(t, dir, "commit", "-q", "-m", message)
	return testenv.Git(t, dir, "rev-parse", "HEAD")
}

func readState(t *testing.T, dir string) State {
	t.Helper()
	state, err := ReadState(vfs.Host, dir)
	if err != nil {
		t.Fatal(err)
	}
	return state
}

func TestReadStateFollowsHead(t *testing.T) {
	dir := testenv.GitRepo(t)
	if state := readState(t, dir); state.Branch != "main" || state.Head != "" || state.Linked() {
		t.Fatalf("unborn branch = %+v", state)
	}
	first := commitFile(t, dir, "a.txt", "a", "first")
	sub := filepath.Join(dir, "sub")
	if err := os.Mkdir(sub, 0755); err != nil {
		t.Fatal(err)
	}
	if state := readState(t, sub); state.Branch != "main" || state.Head != first {
		t.Fatalf("from a subdirectory = %+v, want %s", state, first)
	}

	testenv.Git(t, dir, "checkout", "-q", "-b", "feature/x")
	second := commitFile(t, dir, "b.txt", "b", "second")
	testenv.Git(t, dir, "pack-refs", "--all")
	if state := readState(t, dir); state.Branch != "feature/x" || state.Head != second {
		t.Fatalf("packed reference = %+v, want %s", state, second)
	}
	testenv.Git(t, dir, "checkout", "-q", "--detach", "main")
	if state := readState(t, dir); state.Branch != "" || state.Head != first {
		t.Fatalf("detached = %+v", state)
	}
	if _, err := ReadState(vfs.Host, t.TempDir()); !errors.Is(err, ErrNotGitRepository) {
		t.Fatalf("outside a repository: %v", err)
	}
}

func TestReadStateInLinkedWorktree(t *testing.T) {
	dir := testenv.GitRepo(t)
	commitFile(t, dir, "a.txt", "a", "first")
	linked := filepath.Join(t.TempDir(), "linked")
	testenv.Git(t, dir, "worktree", "add", "-q", "-b", "side", linked)
	side := commitFile(t, linked, "b.txt", "b", "side")
	state := readState(t, linked)
	if !state.Linked() || state.Branch != "side" || state.Head != side {
		t.Fatalf("linked = %+v", state)
	}
	if want := readState(t, dir).Root; state.MainRoot() != want {
		t.Fatalf("main root = %q, want %q", state.MainRoot(), want)
	}
	if main := readState(t, dir); main.Linked() || main.Branch != "main" {
		t.Fatalf("main = %+v", main)
	}
}

func TestReadStateNamesTheOperation(t *testing.T) {
	dir := testenv.GitRepo(t)
	commitFile(t, dir, "a.txt", "base", "base")
	testenv.Git(t, dir, "checkout", "-q", "-b", "side")
	commitFile(t, dir, "a.txt", "side", "side")
	testenv.Git(t, dir, "checkout", "-q", "main")
	commitFile(t, dir, "a.txt", "main", "main")

	testenv.GitFails(t, dir, "merge", "side")
	if state := readState(t, dir); state.Operation != "merge" || state.Branch != "main" {
		t.Fatalf("merge = %+v", state)
	}
	testenv.Git(t, dir, "merge", "--abort")
	testenv.GitFails(t, dir, "cherry-pick", "side")
	if state := readState(t, dir); state.Operation != "cherry-pick" {
		t.Fatalf("cherry-pick = %+v", state)
	}
	testenv.Git(t, dir, "cherry-pick", "--abort")
	testenv.Git(t, dir, "checkout", "-q", "side")
	testenv.GitFails(t, dir, "rebase", "main")
	if state := readState(t, dir); state.Operation != "rebase" || state.Rebasing != "side" || state.Branch != "" {
		t.Fatalf("rebase = %+v", state)
	}
	testenv.Git(t, dir, "rebase", "--abort")
	if state := readState(t, dir); state.Operation != "" || state.Branch != "side" {
		t.Fatalf("after abort = %+v", state)
	}
}

func TestDescribeMove(t *testing.T) {
	dir := testenv.GitRepo(t)
	base := commitFile(t, dir, "a.txt", "a", "base")
	commitFile(t, dir, "b.txt", "b", "add b\n\nwith a body")
	head := commitFile(t, dir, "c/d.txt", "d", "add d")

	move, err := DescribeMove(t.Context(), vfs.Host, dir, base, head)
	if err != nil {
		t.Fatal(err)
	}
	if !move.Forward || move.Added != 2 || !slices.Equal(move.Files, []string{"b.txt", "c/d.txt"}) {
		t.Fatalf("forward = %+v", move)
	}
	if len(move.Commits) != 2 || !strings.HasSuffix(move.Commits[0], " add d") || !strings.HasSuffix(move.Commits[1], " add b") {
		t.Fatalf("commits = %q", move.Commits)
	}
	move, err = DescribeMove(t.Context(), vfs.Host, dir, head, base)
	if err != nil {
		t.Fatal(err)
	}
	if move.Forward || move.More || len(move.Commits) != 0 || len(move.Files) != 2 {
		t.Fatalf("reset = %+v", move)
	}

	linked := filepath.Join(t.TempDir(), "linked")
	testenv.Git(t, dir, "worktree", "add", "-q", "--detach", linked, base)
	if move, err = DescribeMove(t.Context(), vfs.Host, linked, base, head); err != nil || !move.Forward {
		t.Fatalf("from a linked worktree = %+v, %v", move, err)
	}
}

func TestStampFollowsMetadataOnly(t *testing.T) {
	dir := testenv.GitRepo(t)
	commitFile(t, dir, "a.txt", "a", "first")
	stamp := Stamp(vfs.Host, dir)
	if stamp == "" || stamp != Stamp(vfs.Host, dir) {
		t.Fatal("the stamp is not stable")
	}
	if err := os.WriteFile(filepath.Join(dir, "a.txt"), []byte("changed"), 0644); err != nil {
		t.Fatal(err)
	}
	if Stamp(vfs.Host, dir) != stamp {
		t.Fatal("a file edit is not a metadata change")
	}
	step := func(name string, args ...string) {
		t.Helper()
		testenv.Git(t, dir, args...)
		next := Stamp(vfs.Host, dir)
		if next == stamp {
			t.Errorf("%s did not change the stamp", name)
		}
		stamp = next
	}
	step("staging", "add", "-A")
	step("a branch at the same commit", "checkout", "-q", "-b", "side")
	step("a commit", "commit", "-q", "-m", "second")
	remote := t.TempDir()
	testenv.Git(t, remote, "init", "-q", "--bare")
	step("a remote", "remote", "add", "origin", remote)
	step("a push", "push", "-q", "-u", "origin", "side")
	if Stamp(vfs.Host, t.TempDir()) != "" {
		t.Error("a stamp outside a repository")
	}
}
