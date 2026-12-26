package testenv

import (
	"testing"
	"time"

	"github.com/go-git/go-git/v6"
	"github.com/go-git/go-git/v6/plumbing"
	"github.com/go-git/go-git/v6/plumbing/object"
)

// InitRepository commits the files in dir on main, even if dir is empty.
// Only tests comparing behavior with the Git CLI need GitRepo and Git.
func InitRepository(t testing.TB, dir string) {
	t.Helper()
	repo, err := git.PlainInit(dir, false, git.WithDefaultBranch(plumbing.Main))
	if err != nil {
		t.Fatal(err)
	}
	defer repo.Close()
	commitAll(t, repo, "first")
}

// CommitAll stages and commits all changes in a test checkout.
func CommitAll(t testing.TB, dir, message string) plumbing.Hash {
	t.Helper()
	repo, err := git.PlainOpen(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer repo.Close()
	return commitAll(t, repo, message)
}

func commitAll(t testing.TB, repo *git.Repository, message string) plumbing.Hash {
	t.Helper()
	wt, err := repo.Worktree()
	if err != nil {
		t.Fatal(err)
	}
	if err := wt.AddWithOptions(&git.AddOptions{All: true}); err != nil {
		t.Fatal(err)
	}
	head, err := wt.Commit(message, &git.CommitOptions{
		Author:            &object.Signature{Name: "Test", Email: "test@example.com", When: time.Now()},
		AllowEmptyCommits: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	return head
}
