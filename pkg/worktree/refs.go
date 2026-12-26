package worktree

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/go-git/go-git/v6/plumbing"
	"github.com/go-git/go-git/v6/plumbing/storer"
)

func (r *repository) hash(name string) (string, error) {
	ref, err := r.repo.Reference(plumbing.ReferenceName(name), false)
	if errors.Is(err, plumbing.ErrReferenceNotFound) {
		return "", nil
	}
	if err != nil {
		return "", err
	}
	if ref.Type() != plumbing.HashReference {
		return "", fmt.Errorf("expected a direct reference at %s", name)
	}
	return ref.Hash().String(), nil
}

func (r *repository) agentRefs(ctx context.Context) (map[string]Pending, error) {
	refs, err := r.repo.References()
	if err != nil {
		return nil, err
	}
	result := map[string]Pending{}
	err = refs.ForEach(func(ref *plumbing.Reference) error {
		if err := ctx.Err(); err != nil {
			return err
		}
		tail, ok := strings.CutPrefix(ref.Name().String(), refPrefix)
		if !ok || ref.Type() != plumbing.HashReference {
			return nil
		}
		name, kind, ok := strings.Cut(tail, "/")
		if !ok || !validName.MatchString(name) {
			return nil
		}
		p := result[name]
		switch kind {
		case "base":
			p.Base = ref.Hash().String()
		case "head":
			p.Head = ref.Hash().String()
		default:
			return nil
		}
		result[name] = p
		return nil
	})
	return result, err
}

type refEdit struct {
	name          string
	before, after string
}

// Acquire Git's usual ref locks and verify all old values before publishing
// any change. The checkout lock alone cannot protect two Wingman homes using
// the same repository. go-git handles packed references when removing a ref.
func (r *repository) updateRefs(ctx context.Context, edits ...refEdit) error {
	root, err := os.OpenRoot(r.state.CommonDir)
	if err != nil {
		return err
	}
	defer root.Close()
	pending := map[string]bool{}
	defer func() {
		for path := range pending {
			_ = root.Remove(path)
		}
	}()
	for _, edit := range edits {
		if err := plumbing.ReferenceName(edit.name).Validate(); err != nil {
			return err
		}
		name := filepath.FromSlash(edit.name)
		if err := root.MkdirAll(filepath.Dir(name), 0o755); err != nil {
			return err
		}
		lock := name + ".lock"
		f, err := root.OpenFile(lock, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o644)
		if err != nil {
			return err
		}
		pending[lock] = true
		if edit.after != "" {
			_, err = f.WriteString(edit.after + "\n")
		}
		if err := errors.Join(err, f.Close()); err != nil {
			return err
		}
		actual, err := r.hash(edit.name)
		if err != nil {
			return err
		}
		if actual != edit.before {
			return fmt.Errorf("%s changed: %w", edit.name, ErrStale)
		}
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	for _, edit := range edits {
		if edit.before == edit.after {
			continue
		}
		name := filepath.FromSlash(edit.name)
		if edit.after == "" {
			if err := r.repo.Storer.RemoveReference(plumbing.ReferenceName(edit.name)); err != nil {
				return err
			}
		} else {
			if err := root.Rename(name+".lock", name); err != nil {
				return err
			}
			delete(pending, name+".lock")
		}
	}
	return nil
}

func (c *Checkout) changeRefs(ctx context.Context, before, after Pending) error {
	base := refEdit{c.ref("base"), before.Base, after.Base}
	head := refEdit{c.ref("head"), before.Head, after.Head}
	// A published result always needs a base for review. Publish head last
	// and retire it first, even if cleanup stops partway through.
	if after.Base == "" {
		return c.source.updateRefs(ctx, head, base)
	}
	return c.source.updateRefs(ctx, base, head)
}

// mergedElsewhere reports whether a branch or tag other than branch holds head.
func (r *repository) mergedElsewhere(ctx context.Context, head, branch string) (bool, error) {
	start, err := r.repo.CommitObject(plumbing.NewHash(head))
	if err != nil {
		return false, err
	}
	refs, err := r.repo.References()
	if err != nil {
		return false, err
	}
	seen := map[plumbing.Hash]bool{}
	found := false
	err = refs.ForEach(func(ref *plumbing.Reference) error {
		if err := ctx.Err(); err != nil {
			return err
		}
		name := ref.Name()
		if name == plumbing.NewBranchReferenceName(branch) || !(name.IsBranch() || name.IsRemote() || name.IsTag()) || ref.Type() != plumbing.HashReference || seen[ref.Hash()] {
			return nil
		}
		seen[ref.Hash()] = true
		hash := ref.Hash()
		if name.IsTag() {
			id, err := r.repo.ResolveRevision(plumbing.Revision(name))
			if err != nil {
				return nil // A tag can point to a tree or blob.
			}
			hash = *id
		}
		other, err := r.repo.CommitObject(hash)
		if err != nil {
			return err
		}
		found, err = start.IsAncestor(other)
		if err != nil {
			return err
		}
		if found {
			return storer.ErrStop
		}
		return nil
	})
	return found, err
}
