package vfs

import (
	"errors"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"syscall"
)

// root confines access to a directory of any FS. Like os.Root on a system
// without openat, it resolves the links of a name before it uses the name, so
// it does not protect from somebody who swaps a directory for a link meanwhile.
type root struct {
	fsys   FS
	name   string // As opened.
	dir    string // Without links.
	closed atomic.Bool
}

func openRoot(fsys FS, name string) (Root, error) {
	dir, err := EvalSymlinks(fsys, name)
	if err != nil {
		return nil, err
	}
	info, err := fsys.Stat(dir)
	if err != nil {
		return nil, err
	}
	if !info.IsDir() {
		return nil, &fs.PathError{Op: "open", Path: name, Err: syscall.ENOTDIR}
	}
	return &root{fsys: fsys, name: name, dir: dir}, nil
}

func (r *root) System() FS   { return r.fsys }
func (r *root) Name() string { return r.name }
func (r *root) FS() fs.FS    { return rootFS{r} }

func (r *root) Close() error {
	r.closed.Store(true)
	return nil
}

func (r *root) path(op, name string, follow bool) (string, error) {
	if r.closed.Load() {
		return "", &fs.PathError{Op: op, Path: name, Err: os.ErrClosed}
	}
	if name == "" {
		return "", &fs.PathError{Op: op, Path: name, Err: syscall.ENOENT}
	}
	if filepath.VolumeName(name) != "" || IsAbs(name) {
		return "", &fs.PathError{Op: op, Path: name, Err: errEscapes}
	}
	// The directory itself (or one of its parents) may have been replaced
	// by a link since OpenRoot. Never resolve a new operation under that link.
	base, err := EvalSymlinks(r.fsys, r.dir)
	if err != nil {
		return "", rename(err, op, name)
	}
	if base != r.dir {
		return "", &fs.PathError{Op: op, Path: name, Err: errEscapes}
	}
	path, err := resolve(r.fsys, r.dir, name, follow, true)
	if err != nil {
		return "", rename(err, op, name)
	}
	return path, nil
}

// rename reports an error under the name the caller used.
func rename(err error, op, name string) error {
	if inner, ok := errors.AsType[*fs.PathError](err); ok {
		err = inner.Err
	}
	return &fs.PathError{Op: op, Path: name, Err: err}
}

func (r *root) OpenRoot(name string) (Root, error) {
	dir, err := r.path("openat", name, true)
	if err != nil {
		return nil, err
	}
	opened, err := openRoot(r.fsys, dir)
	if err != nil {
		return nil, rename(err, "openat", name)
	}
	opened.(*root).name = filepath.Join(r.name, name)
	return opened, nil
}

func (r *root) OpenFile(name string, flag int, perm fs.FileMode) (File, error) {
	// An exclusive create fails on a link rather than follow it.
	path, err := r.path("openat", name, flag&(os.O_CREATE|os.O_EXCL) != os.O_CREATE|os.O_EXCL)
	if err != nil {
		return nil, err
	}
	file, err := r.fsys.OpenFile(path, flag, perm)
	if err != nil {
		return nil, rename(err, "openat", name)
	}
	return file, nil
}

func (r *root) ReadFile(name string) ([]byte, error) {
	file, err := r.OpenFile(name, os.O_RDONLY, 0)
	if err != nil {
		return nil, err
	}
	defer file.Close()
	return io.ReadAll(file)
}

func (r *root) Stat(name string) (fs.FileInfo, error) {
	path, err := r.path("statat", name, true)
	if err != nil {
		return nil, err
	}
	info, err := r.fsys.Stat(path)
	if err != nil {
		return nil, rename(err, "statat", name)
	}
	return info, nil
}

func (r *root) Lstat(name string) (fs.FileInfo, error) {
	path, err := r.path("lstatat", name, false)
	if err != nil {
		return nil, err
	}
	info, err := r.fsys.Lstat(path)
	if err != nil {
		return nil, rename(err, "lstatat", name)
	}
	return info, nil
}

func (r *root) MkdirAll(name string, perm fs.FileMode) error {
	// Validate the original spelling before splitting it into relative
	// components. Resolve links before ".." instead of cleaning it away.
	if _, err := r.path("mkdirat", name, true); err != nil && (!errors.Is(err, fs.ErrNotExist) || name == "") {
		return err
	}
	current := "."
	for part := range strings.SplitSeq(filepath.ToSlash(name), "/") {
		if part == "" || part == "." {
			continue
		}
		current += "/" + part
		path, err := r.path("mkdirat", current, true)
		if err != nil {
			return err
		}
		if err := MkdirAll(r.fsys, path, perm); err != nil {
			return rename(err, "mkdirat", name)
		}
	}
	return nil
}

func (r *root) entry(op, name string) (string, error) {
	bare, err := entryName(name, r.Lstat)
	if err != nil {
		return "", err
	}
	return r.path(op, bare, false)
}

func (r *root) Remove(name string) error {
	path, err := r.entry("unlinkat", name)
	if err != nil {
		return err
	}
	if path == r.dir {
		return &fs.PathError{Op: "unlinkat", Path: name, Err: syscall.EINVAL}
	}
	if err := r.fsys.Remove(path); err != nil {
		return rename(err, "unlinkat", name)
	}
	return nil
}

func (r *root) RemoveDir(name string) error {
	info, err := r.Lstat(name)
	if err != nil {
		return err
	}
	if !info.IsDir() {
		return &fs.PathError{Op: "unlinkat", Path: name, Err: syscall.ENOTDIR}
	}
	return r.Remove(name)
}

func (r *root) Rename(oldname, newname string) error {
	return r.pair("renameat", oldname, newname, r.fsys.Rename)
}

func (r *root) Link(oldname, newname string) error {
	return r.pair("linkat", oldname, newname, r.fsys.Link)
}

func (r *root) pair(op, oldname, newname string, apply func(string, string) error) error {
	oldpath, err := r.entry(op, oldname)
	if err != nil {
		return err
	}
	newpath, err := r.entry(op, newname)
	if err != nil {
		return err
	}
	if oldpath == r.dir || newpath == r.dir {
		return &os.LinkError{Op: op, Old: oldname, New: newname, Err: syscall.EINVAL}
	}
	return apply(oldpath, newpath)
}

func (r *root) Symlink(oldname, newname string) error {
	path, err := r.path("symlinkat", newname, false)
	if err != nil {
		return err
	}
	if err := r.fsys.Symlink(oldname, path); err != nil {
		return rename(err, "symlinkat", newname)
	}
	return nil
}

func (r *root) Readlink(name string) (string, error) {
	path, err := r.path("readlinkat", name, false)
	if err != nil {
		return "", err
	}
	target, err := r.fsys.Readlink(path)
	if err != nil {
		return "", rename(err, "readlinkat", name)
	}
	return target, nil
}

func (r *root) Chmod(name string, mode fs.FileMode) error {
	path, err := r.path("chmodat", name, true)
	if err != nil {
		return err
	}
	if err := r.fsys.Chmod(path, mode); err != nil {
		return rename(err, "chmodat", name)
	}
	return nil
}

// rootFS is a root under the names of io/fs.
type rootFS struct{ root *root }

var (
	_ fs.ReadDirFS  = rootFS{}
	_ fs.ReadFileFS = rootFS{}
	_ fs.StatFS     = rootFS{}
)

func (f rootFS) check(op, name string) error {
	// On Windows a backslash is valid in io/fs, but not in the name of a file.
	if _, err := filepath.Localize(name); err != nil {
		return &fs.PathError{Op: op, Path: name, Err: fs.ErrInvalid}
	}
	return nil
}

func (f rootFS) Open(name string) (fs.File, error) {
	if err := f.check("open", name); err != nil {
		return nil, err
	}
	file, err := f.root.OpenFile(name, os.O_RDONLY, 0)
	if err != nil {
		return nil, err
	}
	return file, nil
}

func (f rootFS) ReadDir(name string) ([]fs.DirEntry, error) {
	if err := f.check("readdir", name); err != nil {
		return nil, err
	}
	path, err := f.root.path("readdir", name, true)
	if err != nil {
		return nil, err
	}
	return ReadDir(f.root.fsys, path)
}

func (f rootFS) ReadFile(name string) ([]byte, error) {
	if err := f.check("readfile", name); err != nil {
		return nil, err
	}
	return f.root.ReadFile(name)
}

func (f rootFS) Stat(name string) (fs.FileInfo, error) {
	if err := f.check("stat", name); err != nil {
		return nil, err
	}
	return f.root.Stat(name)
}
