// Package worktree gives a session or agent a linked Git checkout. All local
// operations use go-git and the filesystem, including on hosts without Git.
package worktree

import (
	"context"
	"errors"
	"fmt"
	"io"
	"path/filepath"
	"sort"
	"time"

	"github.com/adrianliechti/wingman-agent/pkg/changes"
	"github.com/adrianliechti/wingman-agent/pkg/vfs"
	"github.com/go-git/go-git/v6"
	"github.com/go-git/go-git/v6/plumbing"
	"github.com/go-git/go-git/v6/plumbing/filemode"
	"github.com/go-git/go-git/v6/plumbing/object"
)

type repository struct {
	state    changes.State
	repo     *git.Repository
	autoCRLF string
	fileMode bool
}

// Available reports whether dir is in a Git checkout.
func Available(dir string) bool {
	_, err := changes.ReadState(vfs.Host, dir)
	return err == nil
}

func openRepository(ctx context.Context, dir string) (*repository, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	state, err := changes.ReadState(vfs.Host, dir)
	if err != nil {
		return nil, err
	}
	repo, err := changes.OpenRepository(vfs.Host, state.Root)
	if err != nil {
		return nil, err
	}
	cfg, err := repo.Config()
	if err != nil {
		repo.Close()
		return nil, err
	}
	return &repository{state: state, repo: repo, autoCRLF: cfg.Core.AutoCRLF, fileMode: cfg.Core.FileMode}, nil
}

// A .git file alone could point to the metadata of a different checkout.
// Check Git's reverse link before adopting or deleting a worktree.
func (r *repository) owns(root string, state changes.State) bool {
	if !state.Linked() || state.Root != root || state.CommonDir != r.state.CommonDir ||
		filepath.Dir(state.GitDir) != filepath.Join(r.state.CommonDir, "worktrees") {
		return false
	}
	target, err := linkedPath(state.GitDir)
	return err == nil && target == root
}

func (r *repository) store(o object.Object) (plumbing.Hash, error) {
	encoded := r.repo.Storer.NewEncodedObject()
	if err := o.Encode(encoded); err != nil {
		return plumbing.ZeroHash, err
	}
	if r.repo.Storer.HasEncodedObject(encoded.Hash()) == nil {
		return encoded.Hash(), nil
	}
	return r.repo.Storer.SetEncodedObject(encoded)
}

func (r *repository) commitTree(ctx context.Context, tree, parent, message string) (string, error) {
	if err := ctx.Err(); err != nil {
		return "", err
	}
	author := object.Signature{Name: "Wingman", Email: changes.SnapshotEmail, When: time.Now()}
	hash, err := r.store(&object.Commit{
		Author: author, Committer: author, Message: message + "\n",
		TreeHash: plumbing.NewHash(tree), ParentHashes: []plumbing.Hash{plumbing.NewHash(parent)},
	})
	return hash.String(), err
}

// tree accepts a snapshot tree or a commit. Only full object ids supplied by
// this package are used as revisions.
func (r *repository) tree(revision string) (*object.Tree, error) {
	obj, err := r.repo.Object(plumbing.AnyObject, plumbing.NewHash(revision))
	if err != nil {
		return nil, err
	}
	switch v := obj.(type) {
	case *object.Commit:
		return v.Tree()
	case *object.Tree:
		return v, nil
	default:
		return nil, fmt.Errorf("%s does not name a commit or tree", revision)
	}
}

func (r *repository) commitTreeID(revision string) (string, error) {
	commit, err := r.repo.CommitObject(plumbing.NewHash(revision))
	if err != nil {
		return "", err
	}
	return commit.TreeHash.String(), nil
}

func (r *repository) snapshotCommit(ctx context.Context, parent, message string) (string, error) {
	tree, err := r.snapshotTree(ctx)
	if err != nil {
		return "", err
	}
	current, err := r.commitTreeID(parent)
	if err != nil {
		return "", err
	}
	if tree == current {
		return parent, nil
	}
	return r.commitTree(ctx, tree, parent, message)
}

type entry struct {
	mode filemode.FileMode
	hash plumbing.Hash
}

func (e entry) exists() bool { return e.mode != filemode.Empty }
func (e entry) regular() bool {
	return e.mode == filemode.Regular || e.mode == filemode.Executable || e.mode == filemode.Deprecated
}

type treeChange struct {
	path     string
	from, to entry
}

func (c treeChange) status() string {
	switch {
	case !c.from.exists():
		return "A"
	case !c.to.exists():
		return "D"
	default:
		return "M"
	}
}

func (r *repository) diff(ctx context.Context, from, to string) (object.Changes, error) {
	a, err := r.tree(from)
	if err != nil {
		return nil, err
	}
	b, err := r.tree(to)
	if err != nil {
		return nil, err
	}
	delta, err := object.DiffTreeContext(ctx, a, b)
	if err != nil {
		return nil, err
	}
	sort.Sort(delta)
	return delta, nil
}

func (r *repository) diffTrees(ctx context.Context, from, to string) ([]treeChange, error) {
	delta, err := r.diff(ctx, from, to)
	if err != nil {
		return nil, err
	}
	var list []treeChange
	for _, d := range delta {
		a, b := d.From.TreeEntry, d.To.TreeEntry
		if a.Mode == filemode.Submodule || b.Mode == filemode.Submodule {
			continue
		}
		name := d.From.Name
		if name == "" {
			name = d.To.Name
		}
		list = append(list, treeChange{name, entry{a.Mode, a.Hash}, entry{b.Mode, b.Hash}})
	}
	return list, nil
}

// A nonnegative limit is for the read-only preview. Test object size before
// opening the blob, as even opening one can populate go-git's object cache.
func (r *repository) fileContent(ctx context.Context, hash plumbing.Hash, limit int) ([]byte, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if limit >= 0 {
		size, err := r.repo.Storer.EncodedObjectSize(hash)
		if err != nil {
			return nil, err
		}
		if size > int64(limit) {
			return nil, errPreviewLimit
		}
	}
	blob, err := r.repo.BlobObject(hash)
	if err != nil {
		return nil, err
	}
	reader, err := blob.Reader()
	if err != nil {
		return nil, err
	}
	defer reader.Close()
	data, err := io.ReadAll(reader)
	if err != nil {
		return nil, err
	}
	return data, nil
}

func (r *repository) mergeBase(other *repository) (string, error) {
	ours, err := r.repo.CommitObject(plumbing.NewHash(r.state.Head))
	if err != nil {
		return "", err
	}
	theirs, err := r.repo.CommitObject(plumbing.NewHash(other.state.Head))
	if err != nil {
		return "", err
	}
	bases, err := ours.MergeBase(theirs)
	if err != nil {
		return "", err
	}
	if len(bases) == 0 {
		return "", errors.New("branches have no common ancestor")
	}
	return bases[0].Hash.String(), nil
}
