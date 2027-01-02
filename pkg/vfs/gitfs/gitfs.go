// Package gitfs lets go-git keep a repository in a vfs. By itself go-git opens
// one by path only on the filesystem of the computer, and in a browser not even
// there: it has a separate one in memory.
package gitfs

import (
	"io/fs"
	"os"
	"path/filepath"
	"strings"

	"github.com/adrianliechti/wingman-agent/pkg/vfs"

	"github.com/go-git/go-billy/v6"
	"github.com/go-git/go-billy/v6/util"
)

// New gives go-git access to root, which confines it. The caller closes root
// once go-git is done. Files have no locks: each part of go-git that would take
// one goes on without it.
func New(root vfs.Root) billy.Filesystem { return &filesystem{root} }

type filesystem struct{ root vfs.Root }

var (
	_ billy.Filesystem = (*filesystem)(nil)
	_ billy.Capable    = (*filesystem)(nil)
	_ billy.Chmod      = (*filesystem)(nil)
)

// file has the name that go-git opened it with, relative to the root, because
// go-git passes it back to rename a temporary file.
type file struct {
	vfs.File
	name string
}

func (f *file) Name() string { return f.name }

// relative returns name as the root takes it. Names of go-git are relative to
// the root, with or without a leading slash, or absolute and below it. ".."
// stops at the root.
func (f *filesystem) relative(name string) string {
	name = filepath.FromSlash(name)
	if filepath.IsAbs(name) {
		if rel, err := filepath.Rel(f.root.Name(), name); err == nil && filepath.IsLocal(rel) {
			return rel
		}
	}
	separator := string(filepath.Separator)
	name = strings.TrimLeft(filepath.Join(separator, name[len(filepath.VolumeName(name)):]), separator)
	if name == "" {
		return "."
	}
	return name
}

// created is relative for a file that an operation makes. go-git expects that
// its directory appears with it.
func (f *filesystem) created(name string) (string, error) {
	name = f.relative(name)
	return name, f.root.MkdirAll(filepath.Dir(name), 0o755)
}

func (f *filesystem) Root() string { return f.root.Name() }

func (f *filesystem) Capabilities() billy.Capability {
	return billy.AllCapabilities &^ billy.LockCapability
}

func (f *filesystem) Create(name string) (billy.File, error) {
	return f.OpenFile(name, os.O_RDWR|os.O_CREATE|os.O_TRUNC, 0o666)
}

func (f *filesystem) Open(name string) (billy.File, error) {
	return f.OpenFile(name, os.O_RDONLY, 0)
}

func (f *filesystem) OpenFile(name string, flag int, perm fs.FileMode) (billy.File, error) {
	name = f.relative(name)
	if flag&os.O_CREATE != 0 {
		if err := f.root.MkdirAll(filepath.Dir(name), 0o755); err != nil {
			return nil, err
		}
	}
	opened, err := f.root.OpenFile(name, flag, perm.Perm())
	if err != nil {
		return nil, err
	}
	return &file{File: opened, name: name}, nil
}

func (f *filesystem) TempFile(dir, prefix string) (billy.File, error) {
	return util.TempFile(f, dir, prefix)
}

func (f *filesystem) Stat(name string) (fs.FileInfo, error) {
	return f.root.Stat(f.relative(name))
}

func (f *filesystem) Lstat(name string) (fs.FileInfo, error) {
	return f.root.Lstat(f.relative(name))
}

func (f *filesystem) ReadDir(name string) ([]fs.DirEntry, error) {
	dir, err := f.root.OpenFile(f.relative(name), os.O_RDONLY, 0)
	if err != nil {
		return nil, err
	}
	defer dir.Close()
	return dir.ReadDir(-1)
}

func (f *filesystem) MkdirAll(name string, perm fs.FileMode) error {
	return f.root.MkdirAll(f.relative(name), perm.Perm())
}

func (f *filesystem) Rename(from, to string) error {
	from = f.relative(from)
	if from == "." {
		return billy.ErrBaseDirCannotBeRenamed
	}
	to, err := f.created(to)
	if err != nil {
		return err
	}
	return f.root.Rename(from, to)
}

func (f *filesystem) Remove(name string) error {
	name = f.relative(name)
	if name == "." {
		return billy.ErrBaseDirCannotBeRemoved
	}
	return f.root.Remove(name)
}

func (f *filesystem) Chmod(name string, mode fs.FileMode) error {
	return f.root.Chmod(f.relative(name), mode.Perm())
}

func (f *filesystem) Symlink(target, link string) error {
	link, err := f.created(link)
	if err != nil {
		return err
	}
	return f.root.Symlink(target, link)
}

func (f *filesystem) Readlink(name string) (string, error) {
	target, err := f.root.Readlink(f.relative(name))
	return filepath.ToSlash(target), err
}

func (f *filesystem) Join(elem ...string) string { return filepath.Join(elem...) }

// Chroot creates the directory if it is missing, as go-git expects.
func (f *filesystem) Chroot(name string) (billy.Filesystem, error) {
	name = f.relative(name)
	if err := f.root.MkdirAll(name, 0o755); err != nil {
		return nil, err
	}
	root, err := f.root.OpenRoot(name)
	if err != nil {
		return nil, err
	}
	return New(root), nil
}
