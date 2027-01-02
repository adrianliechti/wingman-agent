// Package vfs provides the filesystem shared by a workspace, its sessions
// and its shell. Host uses the operating system. Memory keeps files in RAM.
package vfs

import (
	"errors"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"syscall"
	"time"

	"github.com/adrianliechti/wingman-agent/internal/pathutil"
)

// ExclusiveCreateFlags opens a new file for writing and fails if a file or
// symlink already occupies the destination.
const ExclusiveCreateFlags = os.O_WRONLY | os.O_CREATE | os.O_EXCL

// FS is a filesystem addressed by absolute path. Its methods follow the
// functions of the same name in package os, including which of them follow a
// symbolic link, and report errors that satisfy fs.ErrNotExist and fs.ErrExist.
type FS interface {
	OpenFile(name string, flag int, perm fs.FileMode) (File, error)
	Stat(name string) (fs.FileInfo, error)
	Lstat(name string) (fs.FileInfo, error)
	Mkdir(name string, perm fs.FileMode) error
	// Remove removes a file or an empty directory.
	Remove(name string) error
	Rename(oldname, newname string) error
	// Link fails with fs.ErrExist rather than replace newname.
	Link(oldname, newname string) error
	Symlink(oldname, newname string) error
	Readlink(name string) (string, error)
	Chmod(name string, mode fs.FileMode) error
	Chtimes(name string, atime, mtime time.Time) error
}

// File is an open file or directory. *os.File implements it.
type File interface {
	fs.File
	io.Writer
	io.Seeker
	io.ReaderAt
	io.WriterAt
	Name() string
	ReadDir(n int) ([]fs.DirEntry, error)
	Chmod(mode fs.FileMode) error
	Truncate(size int64) error
	Sync() error
}

// Root confines access to one directory of an FS, as os.Root does: a name that
// leaves the directory, by itself or through a link, is an error.
type Root interface {
	// System is the filesystem that holds the directory.
	System() FS
	// Name is the path the root was opened with.
	Name() string
	Close() error
	// FS gives read access with the slash-separated names of io/fs.
	FS() fs.FS

	OpenRoot(name string) (Root, error)
	OpenFile(name string, flag int, perm fs.FileMode) (File, error)
	ReadFile(name string) ([]byte, error)
	Stat(name string) (fs.FileInfo, error)
	Lstat(name string) (fs.FileInfo, error)
	MkdirAll(name string, perm fs.FileMode) error
	Remove(name string) error
	// RemoveDir removes an empty directory and never a file or a link.
	RemoveDir(name string) error
	Rename(oldname, newname string) error
	Link(oldname, newname string) error
	// Symlink does not check where the link leads; nothing follows it outside.
	Symlink(oldname, newname string) error
	Readlink(name string) (string, error)
	Chmod(name string, mode fs.FileMode) error
}

// FromFS opens a directory of fsys.
func FromFS(fsys FS, dir string) (Root, error) {
	if fsys == nil {
		return nil, &fs.PathError{Op: "open", Path: dir, Err: fs.ErrInvalid}
	}
	if IsHost(fsys) {
		root, err := FromDir(dir)
		if err != nil {
			return nil, err
		}
		return root, nil
	}
	return openRoot(fsys, dir)
}

// SameSystem checks that two consumers received the same filesystem. Use
// a pointer for stateful implementations so this can be checked by identity.
func SameSystem(a, b FS) bool {
	return a != nil && reflect.ValueOf(a).Comparable() && a == b
}

// SameFile reports whether two infos of one FS describe the same file.
func SameFile(a, b fs.FileInfo) bool {
	if file, ok := a.(interface{ SameFile(fs.FileInfo) bool }); ok {
		return file.SameFile(b)
	}
	return a != nil && b != nil && os.SameFile(a, b)
}

// ReadFile reads a whole file.
func ReadFile(fsys FS, name string) ([]byte, error) {
	file, err := fsys.OpenFile(name, os.O_RDONLY, 0)
	if err != nil {
		return nil, err
	}
	defer file.Close()
	return io.ReadAll(file)
}

// WriteFile creates or replaces a file and the directories above it.
func WriteFile(fsys FS, name string, data []byte, perm fs.FileMode) error {
	if err := MkdirAll(fsys, filepath.Dir(name), 0o755); err != nil {
		return err
	}
	file, err := fsys.OpenFile(name, os.O_WRONLY|os.O_CREATE|os.O_TRUNC, perm)
	if err != nil {
		return err
	}
	_, err = file.Write(data)
	return errors.Join(err, file.Close())
}

// ReadDir lists a directory sorted by name.
func ReadDir(fsys FS, name string) ([]fs.DirEntry, error) {
	file, err := fsys.OpenFile(name, os.O_RDONLY, 0)
	if err != nil {
		return nil, err
	}
	defer file.Close()
	entries, err := file.ReadDir(-1)
	slices.SortFunc(entries, func(a, b fs.DirEntry) int { return strings.Compare(a.Name(), b.Name()) })
	return entries, err
}

// MkdirAll creates a directory and those above it.
func MkdirAll(fsys FS, name string, perm fs.FileMode) error {
	if IsHost(fsys) {
		return os.MkdirAll(name, perm)
	}
	info, err := fsys.Stat(name)
	if err == nil {
		if info.IsDir() {
			return nil
		}
		return &fs.PathError{Op: "mkdir", Path: name, Err: syscall.ENOTDIR}
	}
	if !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	// Preserve symlink/.. pairs when walking up to an existing parent.
	name = trimSeparators(name)
	parent, _ := filepath.Split(name)
	if parent = trimSeparators(parent); parent != "" && parent != name {
		if err := MkdirAll(fsys, parent, perm); err != nil {
			return err
		}
	}
	err = fsys.Mkdir(name, perm)
	if errors.Is(err, fs.ErrExist) {
		// Somebody else created it meanwhile.
		if info, statErr := fsys.Stat(name); statErr == nil && info.IsDir() {
			return nil
		}
	}
	return err
}

func trimSeparators(name string) string {
	root := len(filepath.VolumeName(name)) + 1
	for len(name) > root && os.IsPathSeparator(name[len(name)-1]) {
		name = name[:len(name)-1]
	}
	return name
}

// entryName keeps destructive operations from following a final link via
// a trailing slash, or targeting a parent through a final "." or "..".
func entryName(name string, lstat func(string) (fs.FileInfo, error)) (string, error) {
	bare := trimSeparators(name)
	if base := filepath.Base(bare); base == "." || base == ".." || filepath.Dir(bare) == bare {
		return "", &fs.PathError{Op: "entry", Path: name, Err: fs.ErrInvalid}
	}
	if bare != name {
		info, err := lstat(bare)
		if err != nil {
			return "", err
		}
		if !info.IsDir() {
			// ENOTDIR matches fs.ErrNotExist on Windows. RemoveAll must
			// distinguish an invalid trailing slash from a missing entry.
			return "", &fs.PathError{Op: "entry", Path: name, Err: fs.ErrInvalid}
		}
	}
	return bare, nil
}

// RemoveAll removes a file, or a directory with everything in it. It is no
// error if name does not exist.
func RemoveAll(fsys FS, name string) error {
	if IsHost(fsys) {
		return os.RemoveAll(name)
	}
	if name == "" {
		return nil
	}
	name, err := entryName(name, fsys.Lstat)
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	info, err := fsys.Lstat(name)
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	if info.IsDir() {
		entries, err := ReadDir(fsys, name)
		if err != nil {
			return err
		}
		for _, entry := range entries {
			if err := RemoveAll(fsys, name+string(filepath.Separator)+entry.Name()); err != nil {
				return err
			}
		}
	}
	return fsys.Remove(name)
}

// Abs resolves host paths against the process directory. Other filesystems
// have no implicit working directory.
func Abs(fsys FS, name string) (string, error) {
	if IsHost(fsys) {
		return filepath.Abs(name)
	}
	if !IsAbs(name) {
		return "", &fs.PathError{Op: "abs", Path: name, Err: errors.New("expected an absolute path")}
	}
	return filepath.Clean(name), nil
}

// IsAbs also accepts names rooted without a drive on Windows.
func IsAbs(name string) bool {
	return filepath.IsAbs(name) || name != "" && os.IsPathSeparator(name[0])
}

// top returns the directory above all others on the drive of name, if it has one.
func top(name string) string { return filepath.VolumeName(name) + string(filepath.Separator) }

const maxLinks = 40

// EvalSymlinks returns the path of an existing file with every link resolved.
func EvalSymlinks(fsys FS, name string) (string, error) {
	if IsHost(fsys) {
		return pathutil.Resolve(name)
	}
	if !IsAbs(name) {
		return "", &fs.PathError{Op: "resolve", Path: name, Err: fs.ErrInvalid}
	}
	return resolve(fsys, top(name), name[len(filepath.VolumeName(name)):], true, false)
}

// ResolveExistingPrefix resolves the links of the part of name that exists and
// appends the rest. A link that points nowhere is an error.
func ResolveExistingPrefix(fsys FS, name string) (string, error) {
	if IsHost(fsys) {
		return pathutil.ResolveExistingPrefix(name)
	}
	existing := filepath.Join(top(name), name[len(filepath.VolumeName(name)):])
	var missing []string
	for {
		resolved, err := EvalSymlinks(fsys, existing)
		if err == nil {
			if len(missing) > 0 {
				info, err := fsys.Stat(resolved)
				if err != nil {
					return "", err
				}
				if !info.IsDir() {
					return "", &fs.PathError{Op: "resolve", Path: existing, Err: syscall.ENOTDIR}
				}
			}
			for _, part := range slices.Backward(missing) {
				resolved = filepath.Join(resolved, part)
			}
			return resolved, nil
		}
		if !errors.Is(err, fs.ErrNotExist) || filepath.Dir(existing) == existing {
			return "", err
		}
		if _, err := fsys.Lstat(existing); err == nil {
			return "", &fs.PathError{Op: "resolve", Path: existing, Err: errors.New("link points nowhere")}
		} else if !errors.Is(err, fs.ErrNotExist) {
			return "", err
		}
		missing = append(missing, filepath.Base(existing))
		existing = filepath.Dir(existing)
	}
}

var errEscapes = errors.New("path escapes from parent")

// resolve walks name from base and returns the path without links. With
// confined set, a link or ".." that leaves base is an error. The last element
// may be missing, and is left alone if it is a link and followLast is unset.
func resolve(fsys FS, base, name string, followLast, confined bool) (string, error) {
	pending := strings.Split(filepath.ToSlash(name), "/")
	current := base
	links := 0
	fail := func(err error) (string, error) {
		return "", &fs.PathError{Op: "resolve", Path: name, Err: err}
	}
	for len(pending) > 0 {
		part := pending[0]
		pending = pending[1:]
		switch part {
		case "", ".":
			continue
		case "..":
			if current == base && confined {
				return fail(errEscapes)
			}
			current = filepath.Dir(current)
			continue
		}
		// Windows gives some names a meaning of their own, such as NUL.
		if confined && !filepath.IsLocal(part) {
			return fail(errEscapes)
		}
		next := filepath.Join(current, part)
		last := len(pending) == 0
		info, err := fsys.Lstat(next)
		if err != nil {
			if last && confined && errors.Is(err, fs.ErrNotExist) {
				return next, nil
			}
			return "", err
		}
		if info.Mode()&fs.ModeSymlink == 0 {
			if !last && !info.IsDir() {
				return fail(syscall.ENOTDIR)
			}
			current = next
			continue
		}
		if last && !followLast {
			return next, nil
		}
		if links++; links > maxLinks {
			return fail(syscall.ELOOP)
		}
		target, err := fsys.Readlink(next)
		if err != nil {
			return "", err
		}
		volume := filepath.VolumeName(target)
		if confined && (volume != "" || IsAbs(target)) {
			return fail(errEscapes)
		}
		if volume != "" {
			current = top(target)
		} else if IsAbs(target) {
			current = top(current)
		}
		pending = append(strings.Split(filepath.ToSlash(target[len(volume):]), "/"), pending...)
	}
	return current, nil
}
