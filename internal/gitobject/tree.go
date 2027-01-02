// Package gitobject writes trees and commits using only a repository's
// storage. Both worktree snapshots and virtual checkouts use this path.
package gitobject

import (
	"context"
	"fmt"
	"io/fs"
	"path"
	"sort"

	"github.com/go-git/go-git/v6/plumbing"
	"github.com/go-git/go-git/v6/plumbing/filemode"
	"github.com/go-git/go-git/v6/plumbing/object"
	"github.com/go-git/go-git/v6/plumbing/storer"
)

func Store(dst storer.EncodedObjectStorer, o object.Object) (plumbing.Hash, error) {
	encoded := dst.NewEncodedObject()
	if err := o.Encode(encoded); err != nil {
		return plumbing.ZeroHash, err
	}
	if dst.HasEncodedObject(encoded.Hash()) == nil {
		return encoded.Hash(), nil
	}
	return dst.SetEncodedObject(encoded)
}

// Tree assembles a Git tree from slash-separated file paths.
type Tree struct {
	dirs  map[string][]object.TreeEntry
	files map[string]bool
}

func NewTree() *Tree {
	return &Tree{dirs: map[string][]object.TreeEntry{".": nil}, files: map[string]bool{}}
}

func (t *Tree) Add(name string, mode filemode.FileMode, hash plumbing.Hash) error {
	if name == "." || !fs.ValidPath(name) || t.files[name] {
		return fmt.Errorf("invalid or duplicate tree path %q", name)
	}
	t.files[name] = true
	dir := path.Dir(name)
	t.dirs[dir] = append(t.dirs[dir], object.TreeEntry{Name: path.Base(name), Mode: mode, Hash: hash})
	for parent := path.Dir(dir); parent != "."; parent = path.Dir(parent) {
		if _, ok := t.dirs[parent]; ok {
			break
		}
		t.dirs[parent] = nil
	}
	return nil
}

// Write stores each directory after its children and returns the root hash.
func (t *Tree) Write(ctx context.Context, dst storer.EncodedObjectStorer) (plumbing.Hash, error) {
	var order []string
	for dir := range t.dirs {
		if t.files[dir] {
			return plumbing.ZeroHash, fmt.Errorf("cannot store %s as a file and directory", dir)
		}
		if dir != "." {
			order = append(order, dir)
		}
	}
	sort.Sort(sort.Reverse(sort.StringSlice(order)))
	children := make(map[string][]object.TreeEntry)
	write := func(dir string) (plumbing.Hash, error) {
		if err := ctx.Err(); err != nil {
			return plumbing.ZeroHash, err
		}
		entries := append(children[dir], t.dirs[dir]...)
		sort.Sort(object.TreeEntrySorter(entries))
		return Store(dst, &object.Tree{Entries: entries})
	}
	for _, dir := range order {
		hash, err := write(dir)
		if err != nil {
			return plumbing.ZeroHash, err
		}
		parent := path.Dir(dir)
		children[parent] = append(children[parent], object.TreeEntry{Name: path.Base(dir), Mode: filemode.Dir, Hash: hash})
	}
	return write(".")
}
