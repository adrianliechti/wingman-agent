package vfs

import (
	"errors"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync/atomic"
	"syscall"
)

// Root confines filesystem operations to an open directory. It implements
// io/fs.FS directly. Open, ReadFile, ReadDir, Stat, Lstat and ReadLink take
// slash-separated fs.ValidPath names. OpenRoot, OpenFile and mutations accept
// relative operating system paths, as os.Root does.
//
// Native directory handles stay bound across renames. On js, plan9 and
// virtual systems the directory is checked by path before each operation.
// These systems must prevent concurrent symlink swaps during an operation.
type Root struct {
	fsys     System
	name     string      // As opened.
	native   *os.Root    // Host only.
	dir      string      // Resolved directory on a path-based system.
	identity fs.FileInfo // Original directory when identity is available.
	closed   atomic.Bool
}

var (
	_ fs.ReadDirFS  = (*Root)(nil)
	_ fs.ReadFileFS = (*Root)(nil)
	_ fs.ReadLinkFS = (*Root)(nil)
	_ fs.StatFS     = (*Root)(nil)
	_ io.Closer     = (*Root)(nil)
)

// On js and plan9 os.Root remembers a pathname, not a directory handle.
const pathOnlyHost = runtime.GOOS == "js" || runtime.GOOS == "plan9"

func (r *Root) pinned() bool { return r.native != nil && !pathOnlyHost }

// OpenRoot opens a directory of fsys. The caller must close the returned root.
func OpenRoot(fsys System, name string) (*Root, error) {
	if fsys == nil {
		return nil, &fs.PathError{Op: "open", Path: name, Err: fs.ErrInvalid}
	}
	if IsHost(fsys) && !pathOnlyHost {
		dir, err := os.OpenRoot(name)
		if err != nil {
			return nil, err
		}
		return FromRoot(dir), nil
	}
	r := &Root{fsys: fsys, name: name}
	if err := r.bind(); err != nil {
		return nil, err
	}
	if IsHost(fsys) {
		// Open the resolved path so changing an alias cannot redirect r.
		dir, err := os.OpenRoot(r.dir)
		if err != nil {
			return nil, err
		}
		r.native = dir
	}
	return r, nil
}

// bind records the directory for systems without a pinned handle.
func (r *Root) bind() error {
	dir, err := EvalSymlinks(r.fsys, r.name)
	if err != nil {
		return err
	}
	info, err := r.fsys.Stat(dir)
	if err != nil {
		return err
	}
	if !info.IsDir() {
		return &fs.PathError{Op: "open", Path: r.name, Err: syscall.ENOTDIR}
	}
	r.dir = dir
	// A custom system can supply file information without stable IDs.
	if SameFile(info, info) {
		r.identity = info
	}
	return nil
}

// checkDir rejects a redirected ancestor or a new directory at the old path.
func (r *Root) checkDir() error {
	dir := r.dir
	if r.native != nil {
		dir = r.native.Name()
	}
	base, err := EvalSymlinks(r.fsys, dir)
	if err != nil {
		return err
	}
	if base != r.dir {
		return errEscapes
	}
	var info fs.FileInfo
	if r.native != nil {
		// The caller may also have closed a handle passed to FromRoot.
		info, err = r.native.Stat(".")
	} else if r.identity != nil {
		info, err = r.fsys.Stat(base)
	}
	if err != nil {
		return err
	}
	if r.identity != nil && !SameFile(r.identity, info) {
		return errEscapes
	}
	return nil
}

// System returns the filesystem containing the root, including paths outside it.
func (r *Root) System() System { return r.fsys }

// Name returns the path used to open the directory.
func (r *Root) Name() string { return r.name }

func (r *Root) Close() error {
	if r.native != nil {
		return r.native.Close()
	}
	r.closed.Store(true)
	return nil
}

func (r *Root) path(op, name string, follow bool) (string, error) {
	if r.closed.Load() {
		return "", &fs.PathError{Op: op, Path: name, Err: os.ErrClosed}
	}
	if name == "" {
		return "", &fs.PathError{Op: op, Path: name, Err: syscall.ENOENT}
	}
	if filepath.VolumeName(name) != "" || IsAbs(name) {
		return "", &fs.PathError{Op: op, Path: name, Err: errEscapes}
	}
	if err := r.checkDir(); err != nil {
		return "", rename(err, op, name)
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

// OpenRoot opens a directory within r and confines subsequent access to it.
func (r *Root) OpenRoot(name string) (*Root, error) {
	if r.pinned() {
		dir, err := r.native.OpenRoot(name)
		if err != nil {
			return nil, err
		}
		return FromRoot(dir), nil
	}
	dir, err := r.path("openat", name, true)
	if err != nil {
		return nil, err
	}
	opened, err := OpenRoot(r.fsys, dir)
	if err != nil {
		return nil, rename(err, "openat", name)
	}
	opened.name = filepath.Join(r.name, name)
	return opened, nil
}

// OpenFile opens or creates a file relative to r, as os.Root.OpenFile does.
func (r *Root) OpenFile(name string, flag int, perm fs.FileMode) (File, error) {
	if r.pinned() {
		return hostFile(r.native.OpenFile(name, flag, perm))
	}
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

// Localize checks the io/fs namespace, including Windows names with backslashes.
func validName(op, name string) error {
	if _, err := filepath.Localize(name); err != nil {
		return &fs.PathError{Op: op, Path: name, Err: fs.ErrInvalid}
	}
	return nil
}

func (r *Root) open(name string) (File, error) {
	if err := validName("open", name); err != nil {
		return nil, err
	}
	return r.OpenFile(name, os.O_RDONLY, 0)
}

func (r *Root) Open(name string) (fs.File, error) { return r.open(name) }

func (r *Root) ReadFile(name string) ([]byte, error) {
	return readFile(r.open(name))
}

func (r *Root) ReadDir(name string) ([]fs.DirEntry, error) {
	return readDir(r.open(name))
}

// WriteFile creates or truncates a file in an existing directory.
func (r *Root) WriteFile(name string, data []byte, perm fs.FileMode) error {
	file, err := r.OpenFile(name, os.O_WRONLY|os.O_CREATE|os.O_TRUNC, perm)
	if err != nil {
		return err
	}
	_, err = file.Write(data)
	return errors.Join(err, file.Close())
}

func (r *Root) Stat(name string) (fs.FileInfo, error) {
	if err := validName("stat", name); err != nil {
		return nil, err
	}
	if r.pinned() {
		return r.native.Stat(name)
	}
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

func (r *Root) Lstat(name string) (fs.FileInfo, error) {
	if err := validName("lstat", name); err != nil {
		return nil, err
	}
	if r.pinned() {
		return r.native.Lstat(name)
	}
	return r.lstat(name)
}

func (r *Root) lstat(name string) (fs.FileInfo, error) {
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

func (r *Root) MkdirAll(name string, perm fs.FileMode) error {
	if r.pinned() {
		return r.native.MkdirAll(name, perm)
	}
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

func (r *Root) entry(op, name string) (string, error) {
	bare, err := entryName(name, r.lstat)
	if err != nil {
		return "", err
	}
	return r.path(op, bare, false)
}

func (r *Root) Remove(name string) error {
	if r.pinned() {
		return r.native.Remove(name)
	}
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

// RemoveDir removes an empty directory and never a file or symlink.
func (r *Root) RemoveDir(name string) error {
	if r.native != nil {
		if pathOnlyHost {
			if err := r.checkDir(); err != nil {
				return rename(err, "rmdir", name)
			}
		}
		return removeHostDir(r.native, name)
	}
	info, err := r.lstat(name)
	if err != nil {
		return err
	}
	if !info.IsDir() {
		return &fs.PathError{Op: "unlinkat", Path: name, Err: syscall.ENOTDIR}
	}
	return r.Remove(name)
}

func (r *Root) Rename(oldname, newname string) error {
	if r.pinned() {
		return r.native.Rename(oldname, newname)
	}
	return r.pair("renameat", oldname, newname, r.fsys.Rename)
}

func (r *Root) Link(oldname, newname string) error {
	if r.pinned() {
		return r.native.Link(oldname, newname)
	}
	return r.pair("linkat", oldname, newname, r.fsys.Link)
}

func (r *Root) pair(op, oldname, newname string, apply func(string, string) error) error {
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

// Symlink stores oldname verbatim. Following the link is still confined to r.
func (r *Root) Symlink(oldname, newname string) error {
	if r.pinned() {
		return r.native.Symlink(oldname, newname)
	}
	path, err := r.path("symlinkat", newname, false)
	if err != nil {
		return err
	}
	if err := r.fsys.Symlink(oldname, path); err != nil {
		return rename(err, "symlinkat", newname)
	}
	return nil
}

func (r *Root) ReadLink(name string) (string, error) {
	if err := validName("readlink", name); err != nil {
		return "", err
	}
	if r.pinned() {
		return r.native.Readlink(name)
	}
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

func (r *Root) Chmod(name string, mode fs.FileMode) error {
	if r.pinned() {
		return r.native.Chmod(name, mode)
	}
	path, err := r.path("chmodat", name, true)
	if err != nil {
		return err
	}
	if err := r.fsys.Chmod(path, mode); err != nil {
		return rename(err, "chmodat", name)
	}
	return nil
}
