package worktree

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/adrianliechti/wingman-agent/internal/testenv"
	"github.com/adrianliechti/wingman-agent/pkg/changes"
	"github.com/adrianliechti/wingman-agent/pkg/vfs"
)

func write(t *testing.T, dir, name, content string) {
	t.Helper()
	path := filepath.Join(dir, filepath.FromSlash(name))
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

func read(t *testing.T, dir, name string) string {
	t.Helper()
	data, err := os.ReadFile(filepath.Join(dir, filepath.FromSlash(name)))
	if errors.Is(err, os.ErrNotExist) {
		return "<missing>"
	}
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

const lines = "one\ntwo\nthree\nfour\nfive\nsix\nseven\n"

// Leave the Git CLI to tests which specifically exercise interoperability.
func testRepo(t *testing.T) string {
	t.Helper()
	testenv.UserHome(t)
	testenv.WingmanHome(t)
	dir := t.TempDir()
	write(t, dir, "a.txt", lines)
	write(t, dir, "b.txt", lines)
	write(t, dir, "sub/c.txt", lines)
	write(t, dir, ".gitignore", "*.log\n.env\nbuild/\n")
	testenv.InitRepository(t, dir)
	return dir
}

func open(t *testing.T, dir, id string) *Checkout {
	t.Helper()
	c, err := Open(t.Context(), dir, id)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { c.Close() })
	return c
}

func create(t *testing.T, c *Checkout) bool {
	t.Helper()
	resumed, err := c.Create(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	return resumed
}

func collect(t *testing.T, c *Checkout) *Pending {
	t.Helper()
	pending, err := c.Collect(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	return pending
}

func summary(p *Pending) string {
	if p == nil {
		return ""
	}
	var parts []string
	for _, change := range p.Changes {
		parts = append(parts, change.Status+" "+change.Path)
	}
	return strings.Join(parts, ", ")
}

func merge(t *testing.T, c *Checkout, paths ...string) ([]Update, []Conflict) {
	t.Helper()
	root, err := os.OpenRoot(c.Source)
	if err != nil {
		t.Fatal(err)
	}
	defer root.Close()
	updates, conflicts, err := c.Merge(t.Context(), root, paths)
	if err != nil {
		t.Fatal(err)
	}
	return updates, conflicts
}

func TestCheckoutStartsFromTheFilesAsTheyAre(t *testing.T) {
	dir := testRepo(t)
	write(t, dir, "a.txt", "staged\n")
	testenv.Git(t, dir, "add", "a.txt")
	write(t, dir, "a.txt", "staged and edited\n")
	write(t, dir, "new.txt", "untracked\n")
	write(t, dir, "debug.log", "ignored\n")
	if err := os.Remove(filepath.Join(dir, "b.txt")); err != nil {
		t.Fatal(err)
	}
	before := testenv.Git(t, dir, "status", "--porcelain")

	c := open(t, dir, "agent1")
	if create(t, c) {
		t.Fatal("a new checkout must not count as resumed")
	}
	for name, want := range map[string]string{
		"a.txt": "staged and edited\n", "new.txt": "untracked\n", "b.txt": "<missing>", "debug.log": "<missing>", "sub/c.txt": lines,
	} {
		if got := read(t, c.Dir, name); got != want {
			t.Errorf("%s = %q, want %q", name, got, want)
		}
	}
	if status := testenv.Git(t, c.Dir, "status", "--porcelain"); status != "" {
		t.Errorf("the carried files must look committed: %s", status)
	}
	if after := testenv.Git(t, dir, "status", "--porcelain"); after != before {
		t.Errorf("source status changed from %q to %q", before, after)
	}
	if pending := collect(t, c); pending != nil {
		t.Errorf("nothing changed, got %s", summary(pending))
	}
	if c.exists() {
		t.Error("the checkout must be gone")
	}
	if refs := testenv.Git(t, dir, "for-each-ref", "refs/wingman"); refs != "" {
		t.Errorf("references left: %s", refs)
	}
	if list := testenv.Git(t, dir, "worktree", "list"); strings.Contains(list, "agent1") {
		t.Errorf("Git still lists the checkout: %s", list)
	}
	if entries, _ := os.ReadDir(filepath.Join(os.Getenv("WINGMAN_HOME"), "worktrees")); len(entries) != 0 {
		t.Errorf("left behind: %v", entries)
	}
}

func TestCollectKeepsCommittedAndUncommittedWork(t *testing.T) {
	dir := testRepo(t)
	c := open(t, dir, "agent1")
	create(t, c)
	write(t, c.Dir, "a.txt", "changed\n")
	testenv.Git(t, c.Dir, "commit", "-qam", "agent commit")
	write(t, c.Dir, "added.txt", "added\n")
	if err := os.Remove(filepath.Join(c.Dir, "b.txt")); err != nil {
		t.Fatal(err)
	}
	write(t, c.Dir, "build/out", "ignored\n")

	pending := collect(t, c)
	if got, want := summary(pending), "M a.txt, A added.txt, D b.txt"; got != want {
		t.Fatalf("changes = %q, want %q", got, want)
	}
	if got := testenv.Git(t, dir, "diff", "--name-only", pending.Base, pending.Head); got != "a.txt\nadded.txt\nb.txt" {
		t.Errorf("the report must be readable with git diff: %q", got)
	}
	if c.exists() || read(t, dir, "a.txt") != lines {
		t.Error("collecting must remove the checkout and leave the source alone")
	}

	// A follow-up continues where the agent stopped.
	again := open(t, dir, "agent1")
	if !create(t, again) || read(t, again.Dir, "a.txt") != "changed\n" || read(t, again.Dir, "b.txt") != "<missing>" {
		t.Error("the follow-up must start with the collected files")
	}
	write(t, again.Dir, "b.txt", lines)
	write(t, again.Dir, "a.txt", lines)
	if got := summary(collect(t, again)); got != "A added.txt" {
		t.Errorf("changes are relative to the first start: %q", got)
	}
}

func TestSnapshotRechecksSameSizeEdit(t *testing.T) {
	dir := testRepo(t)
	testenv.Git(t, dir, "config", "core.trustctime", "false")
	repo, err := openRepository(t.Context(), dir)
	if err != nil {
		t.Fatal(err)
	}

	// Simulate two writes in a single filesystem clock tick. The snapshot
	// happens later, when a newly written index would look newer than both.
	stamp := time.Unix(1_700_000_000, 0)
	touch := func(path string) {
		t.Helper()
		if err := os.Chtimes(path, stamp, stamp); err != nil {
			t.Fatal(err)
		}
	}
	path := filepath.Join(dir, "a.txt")
	index := filepath.Join(repo.state.GitDir, "index")
	write(t, dir, "a.txt", "staged\n")
	touch(path)
	testenv.Git(t, dir, "add", "a.txt")
	touch(index)
	write(t, dir, "a.txt", "edited\n")
	touch(path)

	tree, err := repo.snapshotTree(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if got := testenv.Git(t, dir, "show", tree+":a.txt"); got != "edited" {
		t.Errorf("snapshotted %q, want the edit on disk", got)
	}
	if got := testenv.Git(t, dir, "show", ":a.txt"); got != "staged" {
		t.Errorf("source index changed to %q", got)
	}
	if info, err := os.Stat(index); err != nil || !info.ModTime().Equal(stamp) {
		t.Errorf("source index timestamp changed: %v, %v", info, err)
	}
}

func TestMergeCombinesWithLaterEdits(t *testing.T) {
	dir := testRepo(t)
	write(t, dir, "same.txt", "x\n")
	write(t, dir, "gone.txt", "x\n")
	c := open(t, dir, "agent1")
	create(t, c)
	write(t, c.Dir, "a.txt", strings.Replace(lines, "one", "ONE", 1))
	write(t, c.Dir, "b.txt", "agent\n")
	write(t, c.Dir, "same.txt", "both\n")
	write(t, c.Dir, "sub/new.txt", "new\n")
	if err := os.Remove(filepath.Join(c.Dir, "gone.txt")); err != nil {
		t.Fatal(err)
	}
	collect(t, c)

	write(t, dir, "a.txt", strings.Replace(lines, "seven", "SEVEN", 1))
	write(t, dir, "same.txt", "both\n")

	updates, conflicts := merge(t, c)
	if len(conflicts) != 0 {
		t.Fatalf("conflicts: %v", conflicts)
	}
	got := map[string]string{}
	for _, update := range updates {
		got[update.Path] = string(update.After)
		if !update.AfterExists {
			got[update.Path] = "<deleted>"
		}
	}
	want := map[string]string{
		"a.txt":       "ONE\ntwo\nthree\nfour\nfive\nsix\nSEVEN\n",
		"b.txt":       "agent\n",
		"sub/new.txt": "new\n",
		"gone.txt":    "<deleted>",
	}
	if len(got) != len(want) {
		t.Errorf("updates = %v", got)
	}
	for path, content := range want {
		if got[path] != content {
			t.Errorf("%s = %q, want %q", path, got[path], content)
		}
	}
	if read(t, dir, "b.txt") != lines {
		t.Error("merging must not write")
	}
}

func TestMergeReportsConflicts(t *testing.T) {
	dir := testRepo(t)
	write(t, dir, "bin", "\x00one")
	c := open(t, dir, "agent1")
	create(t, c)
	write(t, c.Dir, "a.txt", strings.Replace(lines, "one", "agent", 1))
	write(t, c.Dir, "b.txt", "agent\n")
	write(t, c.Dir, "sub/c.txt", "agent\n")
	write(t, c.Dir, "added.txt", "agent\n")
	write(t, c.Dir, "bin", "\x00two")
	write(t, c.Dir, "taken.log", "agent\n")
	testenv.Git(t, c.Dir, "add", "-f", "taken.log")
	testenv.Git(t, c.Dir, "commit", "-qm", "tracked although ignored")
	collect(t, c)

	write(t, dir, "a.txt", strings.Replace(lines, "one", "user", 1))
	if err := os.Remove(filepath.Join(dir, "b.txt")); err != nil {
		t.Fatal(err)
	}
	write(t, dir, "added.txt", "user\n")
	write(t, dir, "bin", "\x00three")
	write(t, dir, "taken.log", "user\n")

	updates, conflicts := merge(t, c)
	if len(updates) != 1 || updates[0].Path != "sub/c.txt" {
		t.Errorf("updates = %+v", updates)
	}
	want := map[string]string{
		"a.txt":     "same lines",
		"b.txt":     "deleted here",
		"added.txt": "both sides added",
		"bin":       "binary",
		"taken.log": "ignored file",
	}
	for _, conflict := range conflicts {
		if part, ok := want[conflict.Path]; !ok || !strings.Contains(conflict.Reason, part) {
			t.Errorf("unexpected conflict %+v", conflict)
		}
		delete(want, conflict.Path)
	}
	if len(want) != 0 {
		t.Errorf("missing conflicts: %v", want)
	}
}

func TestAppliedPathsLeaveTheRestPending(t *testing.T) {
	dir := testRepo(t)
	c := open(t, dir, "agent1")
	create(t, c)
	write(t, c.Dir, "a.txt", "agent\n")
	write(t, c.Dir, "b.txt", "agent\n")
	if err := os.Remove(filepath.Join(c.Dir, "sub", "c.txt")); err != nil {
		t.Fatal(err)
	}
	collect(t, c)

	root, err := os.OpenRoot(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer root.Close()
	if _, _, err := c.Merge(t.Context(), root, []string{"other.txt"}); err == nil {
		t.Error("a path the agent did not change must fail")
	}
	history, err := changes.New(vfs.Host, dir).HistoryLimit(t.Context(), 0)
	if err != nil || len(history) != 1 || history[0].Summary != "first" {
		t.Errorf("snapshots must not show in the history: %+v, %v", history, err)
	}
	updates, conflicts := merge(t, c, "a.txt", "sub/c.txt")
	if len(updates) != 2 || len(conflicts) != 0 {
		t.Fatalf("updates = %+v, conflicts = %+v", updates, conflicts)
	}
	write(t, dir, "a.txt", "agent\n")
	if err := os.Remove(filepath.Join(dir, "sub", "c.txt")); err != nil {
		t.Fatal(err)
	}
	if err := c.Applied(t.Context(), []string{"a.txt", "sub/c.txt"}); err != nil {
		t.Fatal(err)
	}
	pending, err := c.Pending(t.Context())
	if err != nil || summary(pending) != "M b.txt" {
		t.Fatalf("pending = %q, %v", summary(pending), err)
	}
	if err := c.Applied(t.Context(), nil); err != nil {
		t.Fatal(err)
	}
	if pending, err := c.Pending(t.Context()); err != nil || pending != nil {
		t.Errorf("pending = %q, %v", summary(pending), err)
	}
	// Later work starts from the current files again.
	write(t, dir, "a.txt", "later\n")
	if create(t, c) || read(t, c.Dir, "a.txt") != "later\n" {
		t.Error("applied work must not be resumed")
	}
	collect(t, c)
}

func TestCheckoutBelowTheTopDirectory(t *testing.T) {
	dir := testRepo(t)
	c := open(t, filepath.Join(dir, "sub"), "agent1")
	create(t, c)
	if read(t, c.Dir, "c.txt") != lines {
		t.Fatalf("Dir must be the same directory in the checkout: %s", c.Dir)
	}
	write(t, c.Dir, "c.txt", "agent\n")
	write(t, c.Dir, "../a.txt", "agent\n")
	pending := collect(t, c)
	if summary(pending) != "M c.txt" || pending.Outside != 1 {
		t.Errorf("pending = %+v", pending)
	}
	updates, _ := merge(t, c)
	if len(updates) != 1 || updates[0].Path != "c.txt" {
		t.Errorf("updates = %+v", updates)
	}
}

func TestCheckoutKeepsModesAndSkipsLinks(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("needs file modes and symbolic links")
	}
	dir := testRepo(t)
	c := open(t, dir, "agent1")
	create(t, c)
	if err := os.Chmod(filepath.Join(c.Dir, "a.txt"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("a.txt", filepath.Join(c.Dir, "link")); err != nil {
		t.Fatal(err)
	}
	collect(t, c)
	write(t, dir, "a.txt", "user\n")
	updates, conflicts := merge(t, c)
	if len(updates) != 1 || updates[0].AfterMode != 0o755 || string(updates[0].After) != "user\n" {
		t.Errorf("updates = %+v", updates)
	}
	if len(conflicts) != 1 || conflicts[0].Path != "link" {
		t.Errorf("conflicts = %+v", conflicts)
	}
}

func TestIncludeFileCopiesIgnoredFiles(t *testing.T) {
	dir := testRepo(t)
	write(t, dir, IncludeFile, ".env\nconfig/*.log\nuntracked.txt\n")
	write(t, dir, ".env", "secret\n")
	write(t, dir, "config/local.log", "local\n")
	write(t, dir, "other.log", "other\n")
	c := open(t, dir, "agent1")
	create(t, c)
	if read(t, c.Dir, ".env") != "secret\n" || read(t, c.Dir, "config/local.log") != "local\n" {
		t.Error("matching ignored files must be copied")
	}
	if read(t, c.Dir, "other.log") != "<missing>" {
		t.Error("other ignored files must not be copied")
	}
	if pending := collect(t, c); pending != nil {
		t.Errorf("copied files are not changes: %s", summary(pending))
	}
}

// Agents can write the repository's configuration, so what it names must not
// run when Wingman creates or collects a checkout.
func TestConfiguredProgramsDoNotRun(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("uses shell scripts")
	}
	dir := testRepo(t)
	marker := filepath.Join(t.TempDir(), "ran")
	script := "touch '" + marker + "'"
	hook := filepath.Join(dir, ".git", "hooks", "post-checkout")
	if err := os.MkdirAll(filepath.Dir(hook), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(hook, []byte("#!/bin/sh\n"+script+"\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	monitor := filepath.Join(t.TempDir(), "monitor")
	if err := os.WriteFile(monitor, []byte("#!/bin/sh\n"+script+"\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	testenv.Git(t, dir, "config", "core.fsmonitor", monitor)
	testenv.Git(t, dir, "config", "filter.evil.clean", script+"; cat")
	testenv.Git(t, dir, "config", "filter.evil.smudge", script+"; cat")
	testenv.Git(t, dir, "config", "filter.evil.required", "true")
	write(t, dir, ".gitattributes", "*.txt filter=evil\n")
	write(t, dir, "a.txt", "edited\n")

	c := open(t, dir, "agent1")
	create(t, c)
	write(t, c.Dir, "b.txt", "agent\n")
	if got := summary(collect(t, c)); got != "M b.txt" {
		t.Errorf("changes = %q", got)
	}
	merge(t, c)
	if _, err := os.Stat(marker); err == nil {
		t.Error("a configured program ran")
	}
}

func TestCheckoutLeavesNestedRepositoriesAlone(t *testing.T) {
	dir := testRepo(t)
	nested := testenv.GitRepo(t)
	write(t, nested, "n.txt", "nested\n")
	testenv.Git(t, nested, "add", ".")
	testenv.Git(t, nested, "commit", "-qm", "nested")
	testenv.Git(t, dir, "submodule", "--quiet", "add", nested, "module")
	testenv.Git(t, dir, "commit", "-qm", "submodule")
	testenv.Git(t, dir, "clone", "-q", nested, "embedded")

	c := open(t, dir, "agent1")
	create(t, c)
	write(t, c.Dir, "a.txt", "agent\n")
	if got := summary(collect(t, c)); got != "M a.txt" {
		t.Errorf("changes = %q", got)
	}
	updates, conflicts := merge(t, c)
	if len(updates) != 1 || len(conflicts) != 0 {
		t.Errorf("updates = %+v, conflicts = %+v", updates, conflicts)
	}
}

func TestCheckoutInALinkedWorktree(t *testing.T) {
	dir := testRepo(t)
	linked := filepath.Join(t.TempDir(), "linked")
	testenv.Git(t, dir, "worktree", "add", "-q", "-b", "topic", linked)
	write(t, linked, "a.txt", "linked edit\n")
	c := open(t, linked, "agent1")
	create(t, c)
	if filepath.Base(c.Dir) != filepath.Base(dir) {
		t.Errorf("the checkout is named after the repository: %s", c.Dir)
	}
	if read(t, c.Dir, "a.txt") != "linked edit\n" {
		t.Error("the linked worktree's files must be carried over")
	}
	collect(t, c)
}

func TestCheckoutIsRecoveredAfterACrash(t *testing.T) {
	dir := testRepo(t)
	crashed := open(t, dir, "agent1")
	create(t, crashed)
	write(t, crashed.Dir, "a.txt", "agent\n")

	other := open(t, dir, "agent1")
	if _, err := other.Create(t.Context()); !errors.Is(err, ErrInUse) {
		t.Fatalf("a checkout in use must be refused, got %v", err)
	}
	if _, err := other.Recover(t.Context()); !errors.Is(err, ErrInUse) {
		t.Fatalf("a checkout in use must not be collected, got %v", err)
	}
	crashed.release() // The system does this when a process dies.

	pending, err := other.Recover(t.Context())
	if err != nil || summary(pending) != "M a.txt" {
		t.Fatalf("pending = %q, %v", summary(pending), err)
	}
	if other.exists() {
		t.Error("the recovered checkout must be gone")
	}
	if err := other.Discard(t.Context()); err != nil {
		t.Fatal(err)
	}
	if pending, _ := other.Recover(t.Context()); pending != nil {
		t.Errorf("discarded work came back: %s", summary(pending))
	}
}

func TestCreateFailsWithoutLeftovers(t *testing.T) {
	dir := testRepo(t)
	c := open(t, dir, "agent1")
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err := c.Create(ctx); !errors.Is(err, context.Canceled) {
		t.Fatalf("err = %v", err)
	}
	if entries, _ := os.ReadDir(filepath.Join(os.Getenv("WINGMAN_HOME"), "worktrees")); len(entries) != 0 {
		t.Errorf("left behind: %v", entries)
	}

	big := filepath.Join(dir, "data.bin")
	if err := os.WriteFile(big, nil, 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Truncate(big, maxUntracked+1); err != nil {
		t.Fatal(err)
	}
	if _, err := c.Create(t.Context()); err == nil || !strings.Contains(err.Error(), "data.bin") {
		t.Errorf("err = %v", err)
	}
	if _, err := Open(t.Context(), dir, "../x"); err == nil {
		t.Error("an id must not name a path")
	}
	empty := testenv.GitRepo(t)
	if _, err := Open(t.Context(), empty, "agent1"); err == nil {
		t.Error("a repository without commits must be refused")
	}
}

func TestSessionWorktree(t *testing.T) {
	dir := testRepo(t)
	write(t, dir, "a.txt", "not carried\n")
	s, err := OpenSession(t.Context(), dir, "topic")
	if err != nil {
		t.Fatal(err)
	}
	if !s.New || s.Branch != "wingman/topic" || read(t, s.Dir, "a.txt") != lines || s.SourceChanges(t.Context()) != 1 {
		t.Errorf("session = %+v", s)
	}
	if _, err := OpenSession(t.Context(), dir, "topic"); !errors.Is(err, ErrInUse) {
		t.Errorf("err = %v", err)
	}
	if err := Remove(t.Context(), dir, "topic", true); !errors.Is(err, ErrInUse) {
		t.Errorf("err = %v", err)
	}
	write(t, s.Dir, "a.txt", "work\n")
	if removed, err := s.Close(t.Context()); removed || err != nil {
		t.Fatalf("removed = %v, %v", removed, err)
	}

	if s, err = OpenSession(t.Context(), dir, "topic"); err != nil || s.New || read(t, s.Dir, "a.txt") != "work\n" {
		t.Fatalf("reopen: %+v, %v", s, err)
	}
	testenv.Git(t, s.Dir, "commit", "-qam", "work")
	if removed, err := s.Close(t.Context()); removed || err != nil {
		t.Fatalf("commits must keep the worktree: %v, %v", removed, err)
	}
	list, err := List(t.Context(), dir)
	if err != nil || len(list) != 1 || list[0].Name != "topic" || list[0].Branch != "wingman/topic" || list[0].InUse || list[0].Agent {
		t.Fatalf("list = %+v, %v", list, err)
	}
	// The branch keeps the commits, so nothing is lost.
	if err := Remove(t.Context(), dir, "topic", false); err != nil {
		t.Fatal(err)
	}
	if got := testenv.Git(t, dir, "log", "-1", "--format=%s", "wingman/topic"); got != "work" {
		t.Errorf("branch tip = %q", got)
	}
	if s, err = OpenSession(t.Context(), dir, "topic"); err != nil || read(t, s.Dir, "a.txt") != "work\n" {
		t.Fatalf("the branch must be checked out again: %v", err)
	}
	if _, err := s.Close(t.Context()); err != nil {
		t.Fatal(err)
	}
}

func TestSessionFromDetachedHeadKeepsItsStartingCommit(t *testing.T) {
	ctx := t.Context()
	dir := testRepo(t)
	state, err := changes.ReadState(vfs.Host, dir)
	if err != nil {
		t.Fatal(err)
	}
	write(t, dir, ".git/HEAD", state.Head+"\n")
	s, err := CreateSession(ctx, dir, "from-commit", "")
	if err != nil {
		t.Fatal(err)
	}
	s.Release()
	if s.Base != "" || s.BaseHash != state.Head {
		t.Fatalf("base = %q, starting commit = %q, want detached %q", s.Base, s.BaseHash, state.Head)
	}

	// Reopening after work on the new branch must not move the comparison.
	write(t, s.Dir, "a.txt", "feature\n")
	testenv.CommitAll(t, s.Dir, "feature")
	reopened, err := OpenSession(ctx, dir, s.Name)
	if err != nil {
		t.Fatal(err)
	}
	defer reopened.Release()
	if reopened.New || reopened.Base != "" || reopened.BaseHash != state.Head {
		t.Fatalf("reopened session = %+v", reopened)
	}
}

func TestUnusedSessionWorktreeDisappears(t *testing.T) {
	dir := testRepo(t)
	s, err := OpenSession(t.Context(), dir, "")
	if err != nil {
		t.Fatal(err)
	}
	write(t, s.Dir, "x.log", "ignored\n")
	if removed, err := s.Close(t.Context()); !removed || err != nil {
		t.Fatalf("removed = %v, %v", removed, err)
	}
	if branches := testenv.Git(t, dir, "branch", "--format=%(refname:short)"); branches != "main" {
		t.Errorf("branches = %q", branches)
	}
	if entries, _ := os.ReadDir(filepath.Join(os.Getenv("WINGMAN_HOME"), "worktrees")); len(entries) != 0 {
		t.Errorf("left behind: %v", entries)
	}
}

func TestRemoveRefusesToLoseWork(t *testing.T) {
	dir := testRepo(t)
	other := filepath.Join(t.TempDir(), "mine")
	testenv.Git(t, dir, "worktree", "add", "-q", "-b", "mine", other)
	for _, name := range []string{"dirty", "detached"} {
		s, err := OpenSession(t.Context(), dir, name)
		if err != nil {
			t.Fatal(err)
		}
		write(t, s.Dir, "new.txt", "work\n")
		if name == "detached" {
			testenv.Git(t, s.Dir, "checkout", "-q", "--detach")
			testenv.Git(t, s.Dir, "add", ".")
			testenv.Git(t, s.Dir, "commit", "-qm", "loose")
		}
		if removed, err := s.Close(t.Context()); removed || err != nil {
			t.Fatalf("%s: removed = %v, %v", name, removed, err)
		}
	}
	c := open(t, dir, "agent1")
	create(t, c)
	write(t, c.Dir, "a.txt", "agent\n")
	collect(t, c)

	list, err := List(t.Context(), dir)
	if err != nil {
		t.Fatal(err)
	}
	names := []string{}
	for _, item := range list {
		names = append(names, item.Name)
	}
	slices.Sort(names)
	if !slices.Equal(names, []string{"agent1", "detached", "dirty"}) {
		t.Fatalf("list = %v; the user's own worktree must not be listed", names)
	}
	for name, part := range map[string]string{"dirty": "uncommitted", "detached": "no branch", "agent1": "not applied"} {
		if err := Remove(t.Context(), dir, name, false); err == nil || !strings.Contains(err.Error(), part) {
			t.Errorf("remove %s: %v", name, err)
		}
		if err := Remove(t.Context(), dir, name, true); err != nil {
			t.Errorf("force remove %s: %v", name, err)
		}
	}
	if list, err := List(t.Context(), dir); err != nil || len(list) != 0 {
		t.Errorf("list = %+v, %v", list, err)
	}
	if err := Remove(t.Context(), dir, "mine", true); err == nil {
		t.Error("the user's own worktree must not be removable")
	}
	if read(t, other, "a.txt") != lines {
		t.Error("the user's own worktree was touched")
	}
}
