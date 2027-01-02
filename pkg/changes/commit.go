package changes

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/go-git/go-git/v6"
	"github.com/go-git/go-git/v6/plumbing"
	"github.com/go-git/go-git/v6/plumbing/object"

	"github.com/adrianliechti/wingman-agent/internal/gitobject"
)

// Worktree.Commit reads system and global Git configuration, even with
// an explicit author (to decide whether to sign). On a virtual filesystem
// only the repository itself can supply these settings.
func commitIndex(ctx context.Context, repo *git.Repository, message string) (plumbing.Hash, error) {
	cfg, err := repo.Config()
	if err != nil {
		return plumbing.ZeroHash, err
	}
	if cfg.Commit.GpgSign.IsTrue() {
		return plumbing.ZeroHash, git.ErrNoObjectSigner
	}
	now := time.Now().UTC()
	identity := func(name, email string) object.Signature {
		if name == "" || email == "" || strings.ContainsAny(name+email, "<>\n\r\x00") {
			return object.Signature{}
		}
		return object.Signature{Name: name, Email: email, When: now}
	}
	author := identity(cfg.Author.Name, cfg.Author.Email)
	if author.Name == "" {
		author = identity(cfg.User.Name, cfg.User.Email)
	}
	if author.Name == "" {
		return plumbing.ZeroHash, git.ErrMissingAuthor
	}
	committer := identity(cfg.Committer.Name, cfg.Committer.Email)
	if committer.Name == "" {
		committer = author
	}

	head, err := repo.Storer.Reference(plumbing.HEAD)
	if err != nil {
		return plumbing.ZeroHash, err
	}
	name := head.Name()
	if head.Type() == plumbing.SymbolicReference {
		name = head.Target()
	}
	parent, err := repo.Reference(name, true)
	if err != nil && !errors.Is(err, plumbing.ErrReferenceNotFound) {
		return plumbing.ZeroHash, err
	}
	index, err := repo.Storer.Index()
	if err != nil {
		return plumbing.ZeroHash, err
	}
	if len(index.Entries) == 0 && parent == nil {
		return plumbing.ZeroHash, git.ErrEmptyCommit
	}
	tree := gitobject.NewTree()
	for _, entry := range index.Entries {
		if entry.Stage != 0 {
			return plumbing.ZeroHash, fmt.Errorf("unmerged index entry %q", entry.Name)
		}
		if err := tree.Add(entry.Name, entry.Mode, entry.Hash); err != nil {
			return plumbing.ZeroHash, err
		}
	}
	root, err := tree.Write(ctx, repo.Storer)
	if err != nil {
		return plumbing.ZeroHash, err
	}
	commit := &object.Commit{Author: author, Committer: committer, Message: message, TreeHash: root}
	if parent != nil {
		previous, err := repo.CommitObject(parent.Hash())
		if err != nil {
			return plumbing.ZeroHash, err
		}
		if previous.TreeHash == root {
			return plumbing.ZeroHash, git.ErrEmptyCommit
		}
		commit.ParentHashes = []plumbing.Hash{parent.Hash()}
	}
	hash, err := gitobject.Store(repo.Storer, commit)
	if err != nil {
		return plumbing.ZeroHash, err
	}
	return hash, repo.Storer.CheckAndSetReference(plumbing.NewHashReference(name, hash), parent)
}
