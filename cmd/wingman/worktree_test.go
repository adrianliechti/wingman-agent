package main

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/adrianliechti/wingman-agent/internal/testenv"
)

func TestWorktreeCommands(t *testing.T) {
	testenv.WingmanHome(t)
	repo := testenv.GitRepo(t)
	testenv.Git(t, repo, "commit", "-q", "--allow-empty", "-m", "first")
	t.Chdir(repo)
	if err := os.WriteFile("open.txt", []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}

	var log bytes.Buffer
	dir, leave, err := enterWorktree(t.Context(), repo, "", &log)
	if err != nil || dir != repo {
		t.Fatalf("without a name: %q, %v", dir, err)
	}
	leave("")
	if log.Len() != 0 {
		t.Errorf("without a name nothing is said: %s", log.String())
	}

	if dir, leave, err = enterWorktree(t.Context(), repo, "topic", &log); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(log.String(), "branch wingman/topic") || !strings.Contains(log.String(), "uncommitted changes to 1 file") {
		t.Errorf("log = %s", log.String())
	}
	if err := os.WriteFile(filepath.Join(dir, "work.txt"), []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	run := func(args ...string) (string, error) {
		var out bytes.Buffer
		app := command()
		app.Writer, app.ErrWriter = &out, &out
		err := app.Run(t.Context(), append([]string{"wingman"}, args...))
		return out.String(), err
	}
	if out, err := run("worktree", "list"); err != nil || !strings.Contains(out, "in use") || !strings.Contains(out, dir) {
		t.Errorf("list = %q, %v", out, err)
	}
	if _, err := run("worktree", "remove", "--force", "topic"); err == nil {
		t.Error("a worktree in use must not be removed")
	}
	log.Reset()
	leave("session-1")
	if !strings.Contains(log.String(), "wingman --worktree topic --resume session-1") {
		t.Errorf("log = %s", log.String())
	}
	if out, _ := run("worktree", "list"); !strings.Contains(out, "1 file changed") {
		t.Errorf("list = %q", out)
	}
	if _, err := run("worktree", "remove", "topic"); err == nil || !strings.Contains(err.Error(), "--force") {
		t.Errorf("err = %v", err)
	}
	if _, err := run("worktree", "remove", "topic", "--force"); err != nil {
		t.Error(err)
	}
	if out, _ := run("worktree", "list"); !strings.Contains(out, "No worktrees") {
		t.Errorf("list = %q", out)
	}
}
