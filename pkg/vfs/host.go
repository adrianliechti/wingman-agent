package vfs

import (
	"io/fs"
	"os"
	"path/filepath"
	"time"
)

// Host is the filesystem of the computer, through package os.
var Host FS = hostFS{}

// IsHost reports whether fsys is the filesystem of the computer.
func IsHost(fsys FS) bool {
	_, ok := fsys.(hostFS)
	return ok
}

type hostFS struct{}

func (hostFS) OpenFile(name string, flag int, perm fs.FileMode) (File, error) {
	return hostFile(os.OpenFile(name, flag, perm))
}
func (hostFS) Stat(name string) (fs.FileInfo, error)     { return os.Stat(name) }
func (hostFS) Lstat(name string) (fs.FileInfo, error)    { return os.Lstat(name) }
func (hostFS) Mkdir(name string, perm fs.FileMode) error { return os.Mkdir(name, perm) }
func (hostFS) Remove(name string) error                  { return os.Remove(name) }
func (hostFS) Rename(oldname, newname string) error      { return os.Rename(oldname, newname) }
func (hostFS) Link(oldname, newname string) error        { return os.Link(oldname, newname) }
func (hostFS) Symlink(oldname, newname string) error     { return os.Symlink(oldname, newname) }
func (hostFS) Readlink(name string) (string, error)      { return os.Readlink(name) }
func (hostFS) Chmod(name string, mode fs.FileMode) error { return os.Chmod(name, mode) }
func (hostFS) Chtimes(name string, atime, mtime time.Time) error {
	return os.Chtimes(name, atime, mtime)
}

// hostFile keeps a nil *os.File from becoming a File that is not nil.
func hostFile(file *os.File, err error) (File, error) {
	if err != nil {
		return nil, err
	}
	return file, nil
}

// HostRoot is a Root on a directory of the computer.
type HostRoot struct{ *os.Root }

// FromDir opens a directory of the computer.
func FromDir(dir string) (HostRoot, error) {
	root, err := os.OpenRoot(dir)
	return HostRoot{root}, err
}

// FromRoot is a Root on a directory of the computer that is open already.
func FromRoot(root *os.Root) HostRoot { return HostRoot{root} }

func (r HostRoot) System() FS { return Host }

func (r HostRoot) OpenRoot(name string) (Root, error) {
	root, err := r.Root.OpenRoot(name)
	if err != nil {
		return nil, err
	}
	return FromRoot(root), nil
}

func (r HostRoot) OpenFile(name string, flag int, perm fs.FileMode) (File, error) {
	return hostFile(r.Root.OpenFile(name, flag, perm))
}

// RemoveDir avoids os.Root.Remove, which unlinks an ordinary file if another
// process replaces the empty directory.
func (r HostRoot) RemoveDir(name string) error {
	parent, err := r.Root.OpenFile(filepath.Dir(name), ReadFlags, 0)
	if err != nil {
		return err
	}
	defer parent.Close()
	return removeEmptyDir(parent, filepath.Base(name))
}
