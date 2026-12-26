package worktree

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/adrianliechti/wingman-agent/internal/testenv"
	"github.com/go-git/go-git/v6"
	"github.com/go-git/go-git/v6/plumbing"
	formatcfg "github.com/go-git/go-git/v6/plumbing/format/config"
	"github.com/go-git/go-git/v6/plumbing/object"
)

// No testenv.Git setup here: this must run on a machine without a Git CLI.
func TestWorktreesWithoutExecutables(t *testing.T) {
	ctx := t.Context()
	t.Setenv("PATH", t.TempDir())
	t.Setenv("HOME", t.TempDir())
	t.Setenv("WINGMAN_HOME", t.TempDir())
	dir := t.TempDir()
	repo, err := git.PlainInit(dir, false, git.WithDefaultBranch(plumbing.Main))
	if err != nil {
		t.Fatal(err)
	}
	defer repo.Close()
	wt, err := repo.Worktree()
	if err != nil {
		t.Fatal(err)
	}
	write(t, dir, "src/a.txt", lines)
	write(t, dir, "src/b.txt", "original\n")
	write(t, dir, ".gitignore", "*.log\ncache/\n")
	write(t, dir, IncludeFile, "keep.log\n")
	if err := wt.AddWithOptions(&git.AddOptions{All: true}); err != nil {
		t.Fatal(err)
	}
	head, err := wt.Commit("initial", &git.CommitOptions{Author: &object.Signature{Name: "Test", Email: "test@example.com", When: time.Now()}})
	if err != nil {
		t.Fatal(err)
	}
	write(t, dir, ".git/info/exclude", "local.settings\n")
	write(t, dir, "local.settings", "excluded\n")
	write(t, dir, "keep.log", "private\n")
	write(t, dir, "cache/ignored", "build output\n")
	write(t, dir, "notes.txt", "staged\n")
	if _, err := wt.Add("notes.txt"); err != nil {
		t.Fatal(err)
	}
	write(t, dir, "notes.txt", "working\n")
	write(t, dir, "untracked.txt", "draft\n")
	if !Available(dir) {
		t.Fatal("disabled worktrees without a Git executable")
	}
	idx, err := repo.Storer.Index()
	if err != nil {
		t.Fatal(err)
	}
	note, err := idx.Entry("notes.txt")
	if err != nil {
		t.Fatal(err)
	}
	staged := note.Hash

	session, err := OpenSession(ctx, dir, "stand_alone")
	if err != nil {
		t.Fatal(err)
	}
	if read(t, session.Dir, "notes.txt") != "<missing>" || read(t, session.Dir, "keep.log") != "private\n" {
		t.Error("named worktree did not start from HEAD with included files")
	}
	write(t, session.Dir, "src/b.txt", "branch edit\n")
	session.Release()
	root := reviewRoot(t, dir)
	named, err := PreviewSession(ctx, root, "stand_alone")
	if err != nil || len(named.Files) != 1 || named.Files[0].Path != "src/b.txt" {
		t.Fatalf("named preview: %+v, %v", named, err)
	}
	if _, err := ApplySession(ctx, root, "stand_alone", []string{"src/b.txt"}, named.Revision); err != nil {
		t.Fatal(err)
	}
	if err := Remove(ctx, dir, "stand_alone", false); err == nil {
		t.Fatal("removed a dirty worktree")
	}
	write(t, session.Dir, "src/b.txt", "original\n")
	if err := Remove(ctx, dir, "stand_alone", false); err != nil {
		t.Fatal(err)
	}

	c := open(t, dir, "12345678-abcd")
	create(t, c)
	for file, want := range map[string]string{
		"notes.txt": "working\n", "untracked.txt": "draft\n", "src/b.txt": "branch edit\n",
		"keep.log": "private\n", "cache/ignored": "<missing>", "local.settings": "<missing>",
	} {
		if got := read(t, c.Dir, file); got != want {
			t.Fatalf("%s = %q, want %q", file, got, want)
		}
	}
	write(t, c.Dir, "src/a.txt", strings.Replace(lines, "one", "ONE", 1))
	write(t, c.Dir, "src/b.txt", "agent edit\n")
	// Simulate a process exiting without Collect.
	if err := c.Close(); err != nil {
		t.Fatal(err)
	}
	items, err := List(ctx, dir)
	if err != nil || len(items) != 1 || !items[0].Agent || items[0].InUse || items[0].Path == "" {
		t.Fatalf("interrupted: %+v, %v", items, err)
	}
	saved, err := OpenAgent(ctx, dir, "12345678")
	if err != nil {
		t.Fatal(err)
	}
	defer saved.Close()
	patch, err := saved.Diff(ctx)
	if err != nil || !strings.Contains(string(patch), "+ONE") {
		t.Fatalf("patch: %q, %v", patch, err)
	}
	write(t, dir, "src/a.txt", strings.Replace(lines, "seven", "SEVEN", 1))
	preview, err := saved.Preview(ctx, root)
	if err != nil || len(preview.Files) != 2 {
		t.Fatalf("preview: %+v, %v", preview, err)
	}
	applied, err := saved.Apply(ctx, root, []string{"./src/a.txt", "src/a.txt"}, preview.Revision)
	if err != nil || applied.RecordError != nil || len(applied.Applied) != 1 || read(t, dir, "src/a.txt") != "ONE\ntwo\nthree\nfour\nfive\nsix\nSEVEN\n" {
		t.Fatalf("apply: %+v, %v", applied, err)
	}
	pending, err := saved.Pending(ctx)
	if err != nil || summary(pending) != "M src/b.txt" {
		t.Fatalf("pending: %+v, %v", pending, err)
	}
	if _, err := saved.DiscardPending(ctx, pending.Head); err != nil {
		t.Fatal(err)
	}
	if _, err := saved.Diff(ctx); !errors.Is(err, ErrNoPending) {
		t.Fatalf("after discard: %v", err)
	}
	if h, err := repo.Head(); err != nil || h.Hash() != head || h.Name() != plumbing.Main {
		t.Fatalf("moved HEAD: %v, %v", h, err)
	}
	idx, err = repo.Storer.Index()
	if err != nil {
		t.Fatal(err)
	}
	if note, err = idx.Entry("notes.txt"); err != nil || note.Hash != staged {
		t.Fatal("changed source index")
	}
	if _, err := os.Stat(filepath.Join(c.Dir, ".git")); !os.IsNotExist(err) {
		t.Fatal("agent checkout survived collection")
	}
}

func TestCheckoutObjectFormats(t *testing.T) {
	for _, format := range []formatcfg.ObjectFormat{formatcfg.SHA1, formatcfg.SHA256} {
		t.Run(format.String(), func(t *testing.T) {
			ctx := t.Context()
			testenv.UserHome(t)
			testenv.WingmanHome(t)
			t.Setenv("PATH", t.TempDir())
			dir := t.TempDir()
			repo, err := git.PlainInit(dir, false, git.WithDefaultBranch(plumbing.Main), git.WithObjectFormat(format))
			if err != nil {
				t.Fatal(err)
			}
			defer repo.Close()
			write(t, dir, "nested/data", "initial\n")
			testenv.CommitAll(t, dir, "first")
			write(t, dir, "nested/data", "working\n")
			c := open(t, dir, "00c0ffee-1234")
			create(t, c)
			if got := read(t, c.Dir, "nested/data"); got != "working\n" {
				t.Fatalf("initial checkout = %q", got)
			}
			write(t, c.Dir, "nested/data", "agent\n")
			p := collect(t, c)
			if p == nil || len(p.Head) != format.Size()*2 {
				t.Fatalf("invalid object id: %+v", p)
			}
			result, err := c.Apply(ctx, reviewRoot(t, dir), nil, "")
			if err != nil || result.RecordError != nil || read(t, dir, "nested/data") != "agent\n" {
				t.Fatalf("apply: %+v, %v", result, err)
			}
		})
	}
}

func TestWorktreeCleanupChecksContents(t *testing.T) {
	ctx := t.Context()
	testenv.UserHome(t)
	testenv.WingmanHome(t)
	t.Setenv("PATH", t.TempDir())
	dir := t.TempDir()
	write(t, dir, "file", "one\n")
	testenv.InitRepository(t, dir)
	s, err := OpenSession(ctx, dir, "preserve")
	if err != nil {
		t.Fatal(err)
	}
	defer s.Release()
	// Simulate a program which writes the same number of bytes and restores
	// the original timestamps. The index is newer than the file.
	other, err := openRepository(ctx, s.Dir)
	if err != nil {
		t.Fatal(err)
	}
	idx, err := other.repo.Storer.Index()
	other.repo.Close()
	if err != nil {
		t.Fatal(err)
	}
	file, err := idx.Entry("file")
	if err != nil {
		t.Fatal(err)
	}
	write(t, s.Dir, "file", "two\n")
	stamp := file.ModifiedAt
	if err := os.Chtimes(filepath.Join(s.Dir, "file"), stamp, stamp); err != nil {
		t.Fatal(err)
	}
	later := stamp.Add(time.Minute)
	if err := os.Chtimes(filepath.Join(other.state.GitDir, "index"), later, later); err != nil {
		t.Fatal(err)
	}
	if removed, err := s.Close(ctx); removed || err != nil {
		t.Fatalf("automatic cleanup removed=%v, err=%v", removed, err)
	}
	if err := Remove(ctx, dir, s.Name, false); err == nil || !strings.Contains(err.Error(), "uncommitted") {
		t.Fatalf("manual removal: %v", err)
	}
	if got := read(t, s.Dir, "file"); got != "two\n" {
		t.Fatalf("lost a same-size edit: %q", got)
	}
}

func TestWorktreeLargeReview(t *testing.T) {
	ctx := t.Context()
	testenv.UserHome(t)
	testenv.WingmanHome(t)
	t.Setenv("PATH", t.TempDir())
	dir := t.TempDir()
	old := strings.Repeat("a", maxPreviewFile+1)
	next := strings.Repeat("b", maxPreviewFile+1)
	write(t, dir, "existing", old)
	testenv.InitRepository(t, dir)
	root := reviewRoot(t, dir)
	c := open(t, dir, "abcd1234-5678")
	create(t, c)
	write(t, c.Dir, "added", next)
	write(t, c.Dir, "existing", next)
	write(t, c.Dir, "small", "visible\n")
	collect(t, c)
	p, err := c.Preview(ctx, root)
	if err != nil || len(p.Files) != 3 {
		t.Fatalf("preview: %v", err)
	}
	for _, f := range p.Files[:2] {
		if f.Omitted != previewLimit || f.Conflict != "" || f.Identical || len(f.After)+len(f.Before) != 0 {
			t.Fatalf("incorrect preview for %s: omitted=%q conflict=%q", f.Path, f.Omitted, f.Conflict)
		}
	}
	if p.Files[2].After != "visible\n" {
		t.Fatal("a large file hid a small one")
	}
	write(t, dir, "existing", next)
	if _, err := c.Apply(ctx, root, []string{"small"}, p.Revision); !errors.Is(err, ErrStale) {
		t.Fatalf("did not detect a change to an omitted file: %v", err)
	}
	write(t, dir, "existing", old)
	result, err := c.Apply(ctx, root, []string{"small"}, p.Revision)
	if err != nil || result.RecordError != nil || read(t, dir, "small") != "visible\n" || read(t, dir, "existing") != old || read(t, dir, "added") != "<missing>" {
		t.Fatalf("partial application: %v", err)
	}
	p, err = c.Preview(ctx, root)
	if err != nil || len(p.Files) != 2 {
		t.Fatalf("lost omitted files: %v", err)
	}
	result, err = c.Apply(ctx, root, []string{"added", "existing"}, p.Revision)
	if err != nil || result.RecordError != nil || read(t, dir, "existing") != next || read(t, dir, "added") != next {
		t.Fatalf("explicit application: %v", err)
	}
}

func TestWorktreeReviewLinks(t *testing.T) {
	t.Setenv("PATH", t.TempDir())
	ctx := t.Context()
	dir := testRepo(t)
	const uuid = "89abcdef-1234-5678-9abc-0123456789ab"
	c := open(t, dir, AgentName(uuid))
	if c.ID != "89abcdef-1234" || SavedAgent(ctx, dir, uuid) != "" {
		t.Fatal("an agent with no changes has no review link")
	}
	create(t, c)
	write(t, c.Dir, "b.txt", "new\n")
	collect(t, c)
	if SavedAgent(ctx, dir, uuid) != c.ID || SavedAgent(ctx, dir, "89abcdef") != "" {
		t.Fatal("the task link must use the complete worktree id")
	}
	if _, err := c.Apply(ctx, reviewRoot(t, dir), nil, ""); err != nil {
		t.Fatal(err)
	}
	if SavedAgent(ctx, dir, uuid) != "" {
		t.Fatal("the task link outlived its pending changes")
	}

	sub := filepath.Join(dir, "sub")
	s, err := OpenSession(ctx, sub, "nested")
	if err != nil {
		t.Fatal(err)
	}
	defer s.Release()
	source, name, ok := SessionOrigin(s.Dir)
	if !ok || name != "nested" || source != filepath.Join(c.Source, "sub") {
		t.Fatalf("wrong return directory: %s %s %v", source, name, ok)
	}
	if _, _, ok := SessionOrigin(c.Source); ok {
		t.Fatal("the primary workspace was mistaken for a linked worktree")
	}
	view := open(t, sub, name)
	if err := view.CheckSession(ctx); err != nil {
		t.Fatal(err)
	}
	if err := view.CheckRemoval(ctx); err != nil {
		t.Fatal(err)
	}
	write(t, s.Dir, "new.txt", "working\n")
	if err := view.CheckRemoval(ctx); err == nil {
		t.Fatal("a restored workspace with edits was marked removable")
	}

	// A worker launched from this nested workspace must use its files, and
	// its changes must go back to that workspace only.
	child := open(t, s.Dir, "abcdef12-9999")
	create(t, child)
	if read(t, child.Dir, "new.txt") != "working\n" {
		t.Fatal("the worker missed the named workspace's untracked file")
	}
	write(t, child.Dir, "c.txt", "child\n")
	collect(t, child)
	result, err := child.Apply(ctx, reviewRoot(t, s.Dir), nil, "")
	if err != nil || result.RecordError != nil || read(t, s.Dir, "c.txt") != "child\n" || read(t, sub, "c.txt") != lines {
		t.Fatalf("applied to the wrong workspace: %v", err)
	}
}

func TestNamedWorktreeLineEndings(t *testing.T) {
	ctx := t.Context()
	testenv.UserHome(t)
	testenv.WingmanHome(t)
	t.Setenv("PATH", t.TempDir())
	dir := t.TempDir()
	write(t, dir, "file", lines)
	write(t, dir, "binary", "a\x00b\r\n")
	testenv.InitRepository(t, dir)
	repo, err := git.PlainOpen(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer repo.Close()
	cfg, err := repo.Config()
	if err != nil {
		t.Fatal(err)
	}
	cfg.Core.AutoCRLF = "true"
	cfg.Core.FileMode = false
	if err := repo.SetConfig(cfg); err != nil {
		t.Fatal(err)
	}
	crlf := strings.ReplaceAll(lines, "\n", "\r\n")
	write(t, dir, "file", crlf)
	session, err := OpenSession(ctx, dir, "windows")
	if err != nil {
		t.Fatal(err)
	}
	defer session.Release()
	if data := read(t, session.Dir, "file"); data != crlf {
		t.Fatalf("checkout = %q", data)
	}
	if err := os.Chmod(filepath.Join(session.Dir, "file"), 0o755); err != nil {
		t.Fatal(err)
	}
	root := reviewRoot(t, dir)
	preview, err := PreviewSession(ctx, root, session.Name)
	if err != nil || len(preview.Files) != 0 {
		t.Fatalf("unexpected initial changes: %+v, %v", preview, err)
	}
	write(t, session.Dir, "file", strings.Replace(crlf, "one", "ONE", 1))
	write(t, dir, "file", strings.Replace(crlf, "seven", "SEVEN", 1))
	preview, err = PreviewSession(ctx, root, session.Name)
	if err != nil || len(preview.Files) != 1 || preview.Files[0].Conflict != "" {
		t.Fatalf("changes: %+v, %v", preview, err)
	}
	want := strings.NewReplacer("one", "ONE", "seven", "SEVEN").Replace(crlf)
	if preview.Files[0].After != want {
		t.Fatalf("merged text = %q", preview.Files[0].After)
	}
	if _, err := ApplySession(ctx, root, session.Name, nil, preview.Revision); err != nil {
		t.Fatal(err)
	}
	if read(t, dir, "file") != want || read(t, dir, "binary") != "a\x00b\r\n" {
		t.Fatal("wrong line endings in applied files")
	}
}
