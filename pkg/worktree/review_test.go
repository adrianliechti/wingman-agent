package worktree

import (
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/adrianliechti/wingman-agent/internal/testenv"
)

func reviewRoot(t *testing.T, dir string) *os.Root {
	t.Helper()
	root, err := os.OpenRoot(dir)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { root.Close() })
	return root
}

func TestStaleApplyCannotDropNewerResult(t *testing.T) {
	dir := testRepo(t)
	ctx := t.Context()
	c := open(t, dir, "abcde123-1234")
	create(t, c)
	write(t, c.Dir, "a.txt", "first\n")
	write(t, c.Dir, "b.txt", "second\n")
	old := collect(t, c)
	create(t, c)
	write(t, c.Dir, "a.txt", "newer\n")
	latest := collect(t, c)
	for _, paths := range [][]string{{"b.txt"}, nil} {
		if err := c.markApplied(ctx, old, paths); err == nil {
			t.Fatalf("accepted stale selection %v", paths)
		}
		if got, err := c.Pending(ctx); err != nil || got == nil || got.Base != latest.Base || got.Head != latest.Head {
			t.Fatalf("overwrote newer refs: %+v, %v", got, err)
		}
	}
}

func TestSnapshotCapturesSameSizeEditAtIndexTime(t *testing.T) {
	dir := testRepo(t)
	testenv.Git(t, dir, "config", "core.trustctime", "false")
	stamp := time.Now().Add(-time.Minute).Truncate(time.Second)
	setTime := func(path string) {
		t.Helper()
		if err := os.Chtimes(filepath.Join(dir, path), stamp, stamp); err != nil {
			t.Fatal(err)
		}
	}
	write(t, dir, "fast.txt", "old\n")
	setTime("fast.txt")
	testenv.Git(t, dir, "add", "fast.txt")
	setTime(".git/index")
	write(t, dir, "fast.txt", "new\n")
	setTime("fast.txt")
	c := open(t, dir, "abcde123-1234")
	create(t, c)
	if got := read(t, c.Dir, "fast.txt"); got != "new\n" {
		t.Errorf("snapshot contains %q", got)
	}
	collect(t, c)
	if got := testenv.Git(t, dir, "show", ":fast.txt"); got != "old" {
		t.Errorf("source index changed to %q", got)
	}
}

func TestMismatchedLinkedCheckoutIsPreserved(t *testing.T) {
	dir := testRepo(t)
	ctx := t.Context()
	s, err := OpenSession(ctx, dir, "real")
	if err != nil {
		t.Fatal(err)
	}
	s.Release()
	c := open(t, dir, "copy")
	write(t, c.Dir, ".git", read(t, s.Dir, ".git"))
	write(t, c.Dir, "draft", "keep\n")
	if _, err := OpenSession(ctx, dir, "copy"); err == nil {
		t.Fatal("adopted a copy of another checkout's .git file")
	}
	if err := c.remove(); err == nil {
		t.Fatal("removed a checkout with mismatched metadata")
	}
	if read(t, c.Dir, "draft") != "keep\n" || testenv.Git(t, s.Dir, "branch", "--show-current") != "wingman/real" {
		t.Fatal("lost worktree files or metadata")
	}
}

func TestCheckoutCreationRejectsLinksAndRollsBack(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("creating symlinks requires privileges")
	}
	dir := testRepo(t)
	ctx := t.Context()
	c := open(t, dir, "abcde123-1234")
	outside := t.TempDir()
	if err := os.Symlink(outside, filepath.Dir(c.root)); err != nil {
		t.Fatal(err)
	}
	if _, err := OpenSession(ctx, dir, c.ID); err == nil {
		t.Fatal("created a checkout in a linked directory")
	}
	if err := os.Remove(filepath.Dir(c.root)); err != nil {
		t.Fatal(err)
	}
	// The source subdirectory may have become a link before startup.
	sub := open(t, filepath.Join(dir, "sub"), c.ID)
	if err := os.Rename(filepath.Join(dir, "sub"), filepath.Join(dir, "saved")); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, filepath.Join(dir, "sub")); err != nil {
		t.Fatal(err)
	}
	if _, err := sub.Create(ctx); err == nil {
		t.Fatal("opened a symlink as a workspace")
	}
	if sub.exists() || sub.resolve(ctx, "base") != "" || sub.resolve(ctx, "head") != "" {
		t.Fatal("failed setup left an agent checkout or refs behind")
	}
	if contents, err := os.ReadDir(outside); err != nil || len(contents) != 0 {
		t.Fatalf("outside directory changed: %v, %v", contents, err)
	}
}

func TestReviewAndApplyAfterInterruption(t *testing.T) {
	dir := testRepo(t)
	ctx := t.Context()
	root := reviewRoot(t, dir)
	c := open(t, dir, "12345678-aaaa")
	create(t, c)
	write(t, c.Dir, "a.txt", strings.Replace(lines, "one", "ONE", 1))
	write(t, c.Dir, "b.txt", "from agent\n")
	write(t, c.Dir, "added.txt", "added\n")
	write(t, c.Dir, ".wingman/config", "protected\n")
	write(t, c.Dir, "binary", "a\x00b")
	write(t, dir, "a.txt", strings.Replace(lines, "seven", "SEVEN", 1))
	write(t, dir, "b.txt", "from user\n")
	other, err := OpenAgent(ctx, dir, "12345678")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := other.Preview(ctx, root); !errors.Is(err, ErrInUse) {
		t.Fatalf("running preview: %v", err)
	}
	if _, err := other.Apply(ctx, root, nil, ""); !errors.Is(err, ErrInUse) {
		t.Fatalf("running apply: %v", err)
	}
	if _, err := other.DiscardPending(ctx, ""); !errors.Is(err, ErrInUse) {
		t.Fatalf("running discard: %v", err)
	}
	c.release() // Simulate exit before Collect.
	preview, err := other.Preview(ctx, root)
	if err != nil {
		t.Fatal(err)
	}
	if len(preview.Files) != 5 || preview.Revision == "" || c.exists() {
		t.Fatalf("preview: %+v", preview)
	}
	files := map[string]PreviewFile{}
	for _, f := range preview.Files {
		files[f.Path] = f
	}
	if f := files["a.txt"]; f.Before != read(t, dir, "a.txt") || f.After != "ONE\ntwo\nthree\nfour\nfive\nsix\nSEVEN\n" || f.Conflict != "" {
		t.Fatalf("merged preview: %+v", f)
	}
	if f := files["b.txt"]; f.Conflict == "" || f.Before != lines || f.After != "from agent\n" {
		t.Fatalf("conflict preview: %+v", f)
	}
	if files["binary"].Omitted != "Binary file" || files[".wingman/config"].Conflict != "protected configuration" {
		t.Fatalf("unsafe preview: %+v", files)
	}
	for _, paths := range [][]string{{}, {"added.txt", "../bad"}, {"nope"}, {"a.txt", "b.txt", "invented"}} {
		if _, err := other.Apply(ctx, root, paths, preview.Revision); err == nil {
			t.Fatalf("accepted paths %v", paths)
		}
	}
	if _, err := os.Stat(filepath.Join(dir, "added.txt")); !os.IsNotExist(err) {
		t.Fatal("preview or invalid selection wrote changes")
	}
	result, err := other.Apply(ctx, root, []string{"a.txt", "a.txt", "./a.txt", "b.txt", ".wingman/config"}, preview.Revision)
	if err != nil || result.RecordError != nil || !slices.Equal(result.Applied, []string{"a.txt"}) || len(result.Conflicts) != 2 {
		t.Fatalf("partial apply: %+v, %v", result, err)
	}
	if read(t, dir, "a.txt") != files["a.txt"].After || read(t, dir, "b.txt") != "from user\n" {
		t.Fatal("files differ from preview")
	}
	if _, err := other.DiscardPending(ctx, preview.Head); !errors.Is(err, ErrStale) {
		t.Fatalf("stale discard: %v", err)
	}
	next, err := other.Preview(ctx, root)
	if err != nil || len(next.Files) != 4 {
		t.Fatalf("after partial apply: %+v, %v", next, err)
	}
	write(t, dir, "added.txt", "edit after preview\n")
	if _, err := other.Apply(ctx, root, []string{"added.txt"}, next.Revision); !errors.Is(err, ErrStale) {
		t.Fatalf("stale apply: %v", err)
	}
	if read(t, dir, "added.txt") != "edit after preview\n" {
		t.Fatal("overwrote user's later change")
	}
	if n, err := other.DiscardPending(ctx, next.Head); n != 4 || err != nil {
		t.Fatalf("discard: %d, %v", n, err)
	}
	if _, err := other.Preview(ctx, root); !errors.Is(err, ErrNoPending) {
		t.Fatalf("preview after discard: %v", err)
	}
}

func TestApplyKeepsOutsideChangesWithTheSameName(t *testing.T) {
	dir := testRepo(t)
	ctx := t.Context()
	sub := filepath.Join(dir, "sub")
	c := open(t, sub, "12345678-abcd")
	create(t, c)
	write(t, c.Dir, "c.txt", "inside\n")
	write(t, c.Dir, "../c.txt", "outside\n")
	collect(t, c)
	root := reviewRoot(t, sub)
	if _, err := c.DiscardPending(ctx, ""); err == nil {
		t.Fatal("allowed discard of hidden work")
	}
	diff, err := c.Diff(ctx)
	if err != nil || strings.Contains(string(diff), "outside") || !strings.Contains(string(diff), "inside") {
		t.Fatalf("diff: %s, %v", diff, err)
	}
	result, err := c.Apply(ctx, root, nil, "")
	if err != nil || result.RecordError != nil || read(t, sub, "c.txt") != "inside\n" {
		t.Fatalf("apply: %+v, %v", result, err)
	}
	full := open(t, dir, c.ID)
	if p, err := full.Pending(ctx); err != nil || summary(p) != "A c.txt" {
		t.Fatalf("lost outside change: %+v, %v", p, err)
	}
	if _, err := full.Apply(ctx, reviewRoot(t, dir), nil, ""); err != nil || read(t, dir, "c.txt") != "outside\n" {
		t.Fatalf("recovery: %v", err)
	}
}

func TestAmbiguousAgentAndNamedWorktrees(t *testing.T) {
	dir := testRepo(t)
	ctx := t.Context()
	for _, id := range []string{"a1234567-1111", "a1234567-2222"} {
		c := open(t, dir, id)
		create(t, c)
		write(t, c.Dir, "b.txt", id)
		collect(t, c)
		if _, err := OpenSession(ctx, dir, id); err == nil {
			t.Fatal("created a named worktree over saved work")
		}
	}
	if _, err := OpenAgent(ctx, dir, "a1234567"); err == nil || !strings.Contains(err.Error(), "several agents") {
		t.Fatalf("ambiguous id: %v", err)
	}
	for _, id := range []string{"a123", "../tmp", "*", "a1234567-1111/../x"} {
		if _, err := OpenAgent(ctx, dir, id); err == nil {
			t.Fatalf("accepted %q", id)
		}
	}
	s, err := OpenSession(ctx, dir, "abcde123-1234")
	if err != nil {
		t.Fatal(err)
	}
	write(t, s.Dir, "b.txt", "keep\n")
	s.Release()
	agent := open(t, dir, s.Name)
	if _, err := agent.Preview(ctx, reviewRoot(t, dir)); err == nil {
		t.Fatal("collected a named worktree")
	}
	if err := agent.Discard(ctx); err == nil {
		t.Fatal("discarded a named worktree")
	}
	if read(t, s.Dir, "b.txt") != "keep\n" {
		t.Fatal("lost named worktree")
	}
	if err := Remove(ctx, dir, s.Name, true); err != nil {
		t.Fatal(err)
	}
}

func TestPreviewAlreadyPresentDoesNotRewrite(t *testing.T) {
	dir := testRepo(t)
	ctx := t.Context()
	c := open(t, dir, "1234abcd-5678")
	create(t, c)
	write(t, c.Dir, "a.txt", "same edit\n")
	if err := os.Remove(filepath.Join(c.Dir, "b.txt")); err != nil {
		t.Fatal(err)
	}
	collect(t, c)
	write(t, dir, "a.txt", "same edit\n")
	root := reviewRoot(t, dir)
	p, err := c.Preview(ctx, root)
	if err != nil || len(p.Files) != 2 || !p.Files[0].Identical || p.Files[1].Status != "D" || p.Files[1].After != "" {
		t.Fatalf("preview: %+v, %v", p, err)
	}
	result, err := c.Apply(ctx, root, nil, p.Revision)
	if err != nil || len(result.Applied) != 2 || !slices.Equal(result.Updated, []string{"b.txt"}) || len(result.Written) != 1 {
		t.Fatalf("apply: %+v, %v", result, err)
	}
	if _, err := os.Stat(filepath.Join(dir, "b.txt")); !os.IsNotExist(err) {
		t.Fatalf("deletion: %v", err)
	}
}

func TestReviewIgnoresUnrelatedFilesAndHandlesPackedRefs(t *testing.T) {
	ctx := t.Context()
	testenv.UserHome(t)
	testenv.WingmanHome(t)
	t.Setenv("PATH", t.TempDir())
	dir := t.TempDir()
	write(t, dir, "a.txt", "initial\n")
	write(t, dir, "b.txt", "initial\n")
	testenv.InitRepository(t, dir)
	root := reviewRoot(t, dir)
	c := open(t, dir, "abcde123-1234")
	create(t, c)
	write(t, c.Dir, "a.txt", "updated\n")
	write(t, c.Dir, "b.txt", "pending\n")
	collect(t, c)
	if err := c.source.repo.Storer.PackRefs(); err != nil {
		t.Fatal(err)
	}
	// A large, unrelated artifact created after collection should neither
	// block review nor have its contents copied to the object database.
	write(t, dir, "unrelated", "")
	if err := os.Truncate(filepath.Join(dir, "unrelated"), maxUntracked+1); err != nil {
		t.Fatal(err)
	}
	preview, err := c.Preview(ctx, root)
	if err != nil {
		t.Fatal(err)
	}
	write(t, dir, "unrelated", "changed again\n")
	result, err := c.Apply(ctx, root, []string{"a.txt"}, preview.Revision)
	if err != nil || result.RecordError != nil || read(t, dir, "a.txt") != "updated\n" {
		t.Fatalf("apply over packed refs: %+v, %v", result, err)
	}
	remaining, err := c.Pending(ctx)
	if err != nil || summary(remaining) != "M b.txt" {
		t.Fatalf("pending: %+v, %v", remaining, err)
	}
	if err := c.source.repo.Storer.PackRefs(); err != nil {
		t.Fatal(err)
	}
	if n, err := c.DiscardPending(ctx, remaining.Head); n != 1 || err != nil {
		t.Fatalf("discard packed refs: %d, %v", n, err)
	}
	if list, err := List(ctx, dir); err != nil || len(list) != 0 {
		t.Fatalf("after discard: %+v, %v", list, err)
	}
}

func TestMergeTextWholeLines(t *testing.T) {
	for _, tc := range []struct {
		name, ours, base, theirs, want string
	}{
		{"shared and separate", "1\nb\n3\nd\ne\n", "a\nb\nc\nd\ne\n", "1\nb\nc\nd\n5\n", "1\nb\n3\nd\n5\n"},
		{"retain final newline", "Ä\r\nb\r\nc", "a\r\nb\r\nc", "a\r\nb\r\n茶\r\n", "Ä\r\nb\r\n茶\r\n"},
		{"deletion and addition", "b\nc\n", "a\nb\nc\n", "a\nb\nc\nd\n", "b\nc\nd\n"},
		{"same lines", "a\nB\nc\n", "a\nb\nc\n", "a\n2\nc\n", ""},
		{"different additions", "a\n", "", "b\n", ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got, clean, err := mergeText(t.Context(), []byte(tc.ours), []byte(tc.base), []byte(tc.theirs))
			if err != nil || clean != (tc.want != "") || string(got) != tc.want {
				t.Fatalf("merge = %q, %v, %v", got, clean, err)
			}
		})
	}
}

func TestRecoveryRefusesIncompleteCheckout(t *testing.T) {
	ctx := t.Context()
	dir := testRepo(t)
	c := open(t, dir, "1234abcd-fedc")
	create(t, c)
	if err := os.Remove(filepath.Join(c.Dir, "b.txt")); err != nil {
		t.Fatal(err)
	}
	checkout, err := openRepository(ctx, c.Dir)
	if err != nil {
		t.Fatal(err)
	}
	checkout.repo.Close()
	if err := os.Remove(filepath.Join(checkout.state.GitDir, "index")); err != nil {
		t.Fatal(err)
	}
	other := open(t, dir, c.ID)
	if _, err := other.Collect(ctx); !errors.Is(err, ErrInUse) {
		t.Fatalf("collected an active checkout: %v", err)
	}
	c.release()
	if _, err := other.Apply(ctx, reviewRoot(t, dir), nil, ""); err == nil || !strings.Contains(err.Error(), "incomplete") {
		t.Fatalf("accepted partial checkout: %v", err)
	}
	if read(t, dir, "b.txt") != lines || read(t, c.Dir, "a.txt") != lines {
		t.Fatal("lost files during incomplete setup")
	}
	if err := other.Discard(ctx); err != nil {
		t.Fatal(err)
	}
}

func TestSessionRemovalRespectsLocksAndSwitchedBranch(t *testing.T) {
	ctx := t.Context()
	dir := testRepo(t)
	s, err := OpenSession(ctx, dir, "safe")
	if err != nil {
		t.Fatal(err)
	}
	s.Release()
	testenv.Git(t, dir, "worktree", "lock", s.Dir)
	for _, force := range []bool{false, true} {
		if err := Remove(ctx, dir, "safe", force); err == nil || !strings.Contains(err.Error(), "locked") {
			t.Fatalf("remove locked with force=%v: %v", force, err)
		}
	}
	testenv.Git(t, dir, "worktree", "unlock", s.Dir)
	testenv.Git(t, s.Dir, "checkout", "-qb", "wingman/another")
	if _, err := OpenSession(ctx, dir, "another"); err == nil || !strings.Contains(err.Error(), "already checked out") {
		t.Fatalf("duplicate branch: %v", err)
	}
	if err := Remove(ctx, dir, "safe", false); err != nil {
		t.Fatal(err)
	}
	testenv.Git(t, dir, "show-ref", "--verify", "refs/heads/wingman/another")
}
