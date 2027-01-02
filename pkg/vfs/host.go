package vfs

import (
	"io/fs"
	"os"
	"path/filepath"
)

// Host is the filesystem of the computer, through package os.
var Host System = hostFS{}

// IsHost reports whether fsys is the filesystem of the computer.
func IsHost(fsys System) bool {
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

// hostFile keeps a nil *os.File from becoming a File that is not nil.
func hostFile(file *os.File, err error) (File, error) {
	if err != nil {
		return nil, err
	}
	return file, nil
}

// FromRoot wraps an open native directory. Closing either handle closes both.
func FromRoot(root *os.Root) *Root {
	r := &Root{fsys: Host, name: root.Name(), native: root}
	if pathOnlyHost && r.bind() != nil {
		// A supplied handle can already be closed or have lost its directory.
		r.closed.Store(true)
	}
	return r
}

// NativeRoot returns the underlying handle for host-only integrations, or nil
// for a virtual filesystem. The caller borrows the handle from root.
func NativeRoot(root *Root) *os.Root { return root.native }

// A separate unlink operation prevents a replacement file from being
// removed if another process swaps it for the directory.
func removeHostDir(root *os.Root, name string) error {
	name, err := entryName(name, root.Lstat)
	if err != nil {
		return err
	}
	// Dir cleans away link/.. before Root has a chance to resolve the link.
	dir, base := filepath.Split(name)
	if dir == "" {
		dir = "."
	}
	parent, err := root.OpenFile(trimSeparators(dir), ReadFlags, 0)
	if err != nil {
		return err
	}
	defer parent.Close()
	return removeEmptyDir(parent, base)
}
