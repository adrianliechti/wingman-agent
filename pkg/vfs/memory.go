package vfs

import (
	"io"
	"io/fs"
	"maps"
	"math"
	"os"
	pathpkg "path"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"syscall"
	"time"
)

// Memory is a System that keeps everything in memory. It records permissions
// without enforcing them: whoever holds it may read and write all of it.
type Memory struct {
	mu      sync.RWMutex
	root    *node
	lastID  uint64
	changed func(name string)
}

// node is a file, directory or link. A file has a name per directory entry
// that refers to it, so links and renames keep its identity.
type node struct {
	id      uint64
	mode    fs.FileMode
	modTime time.Time
	links   int
	data    []byte           // Of a file.
	target  string           // Of a symbolic link.
	entries map[string]*node // Of a directory.
}

func NewMemory() *Memory {
	m := &Memory{}
	m.root = m.node(fs.ModeDir | 0o755)
	return m
}

func (m *Memory) node(mode fs.FileMode) *node {
	m.lastID++
	n := &node{id: m.lastID, mode: mode, modTime: time.Now(), links: 1}
	if mode.IsDir() {
		n.entries = map[string]*node{}
	}
	return n
}

// OnChange calls changed with the path of every later change. It runs without
// the lock of the filesystem and must be set before others use the filesystem.
func (m *Memory) OnChange(changed func(name string)) { m.changed = changed }

func (m *Memory) notify(names ...string) {
	if m.changed == nil {
		return
	}
	for _, name := range names {
		m.changed(clean(name))
	}
}

func clean(name string) string { return pathpkg.Clean("/" + filepath.ToSlash(name)) }

// find returns the node at name, its directory and its name there. The node is
// nil if only the directory exists. The name of a link that is followed is the
// one of its target.
func (m *Memory) find(name string, follow bool) (parent *node, base string, n *node, err error) {
	if name == "" {
		return nil, "", nil, syscall.ENOENT
	}
	if strings.IndexByte(name, 0) >= 0 {
		return nil, "", nil, syscall.EINVAL
	}
	type step struct {
		node *node
		name string
	}
	slash := filepath.ToSlash(name)
	stack := []step{{node: m.root, name: "/"}}
	pending := strings.Split(slash, "/")
	links := 0
	for len(pending) > 0 {
		part := pending[0]
		pending = pending[1:]
		current := stack[len(stack)-1].node
		if current == nil {
			return nil, "", nil, syscall.ENOENT
		}
		if !current.mode.IsDir() {
			return nil, "", nil, syscall.ENOTDIR
		}
		if part == "" || part == "." {
			continue
		}
		if part == ".." {
			if len(stack) > 1 {
				stack = stack[:len(stack)-1]
			}
			continue
		}
		next := current.entries[part]
		last := len(pending) == 0
		if next != nil && next.mode&fs.ModeSymlink != 0 && (follow || !last) {
			if links++; links > maxLinks {
				return nil, "", nil, syscall.ELOOP
			}
			if IsAbs(next.target) {
				stack = stack[:1]
			}
			pending = append(strings.Split(next.target, "/"), pending...)
			continue
		}
		stack = append(stack, step{node: next, name: part})
	}
	end := stack[len(stack)-1]
	if len(stack) == 1 {
		return nil, end.name, end.node, nil
	}
	return stack[len(stack)-2].node, end.name, end.node, nil
}

func (m *Memory) existing(name string, follow bool) (*node, error) {
	_, _, n, err := m.find(name, follow)
	if err == nil && n == nil {
		err = syscall.ENOENT
	}
	return n, err
}

// add names n in a directory and remove drops a name; both change the directory.
func (parent *node) add(base string, n *node) {
	parent.entries[base] = n
	parent.modTime = time.Now()
}

func (parent *node) remove(base string) {
	parent.entries[base].links--
	delete(parent.entries, base)
	parent.modTime = time.Now()
}

func pathError(op, name string, err error) error {
	return &fs.PathError{Op: op, Path: name, Err: err}
}

func (m *Memory) OpenFile(name string, flag int, perm fs.FileMode) (File, error) {
	file, changed, err := m.open(name, flag, perm)
	if err != nil {
		return nil, pathError("open", name, err)
	}
	if changed {
		m.notify(name)
	}
	return file, nil
}

func (m *Memory) open(name string, flag int, perm fs.FileMode) (_ *memoryFile, changed bool, _ error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	exclusive := flag&os.O_CREATE != 0 && flag&os.O_EXCL != 0
	parent, base, n, err := m.find(name, !exclusive)
	if err != nil {
		return nil, false, err
	}
	writes := flag&(os.O_WRONLY|os.O_RDWR) != 0
	switch {
	case n == nil && flag&os.O_CREATE == 0:
		return nil, false, syscall.ENOENT
	case n == nil:
		n = m.node(perm.Perm())
		parent.add(base, n)
		changed = true
	case exclusive:
		return nil, false, syscall.EEXIST
	case n.mode.IsDir() && (writes || flag&os.O_CREATE != 0):
		return nil, false, syscall.EISDIR
	case flag&os.O_TRUNC != 0 && writes && len(n.data) > 0:
		n.data, n.modTime = nil, time.Now()
		changed = true
	}
	return &memoryFile{
		fs: m, node: n, name: name, writes: writes,
		reads: flag&os.O_WRONLY == 0, appends: flag&os.O_APPEND != 0,
	}, changed, nil
}

func (m *Memory) Stat(name string) (fs.FileInfo, error)  { return m.stat("stat", name, true) }
func (m *Memory) Lstat(name string) (fs.FileInfo, error) { return m.stat("lstat", name, false) }

func (m *Memory) stat(op, name string, follow bool) (fs.FileInfo, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	n, err := m.existing(name, follow)
	if err != nil {
		return nil, pathError(op, name, err)
	}
	return n.info(pathpkg.Base(filepath.ToSlash(name))), nil
}

func (m *Memory) Mkdir(name string, perm fs.FileMode) error {
	// A drive such as C:/ is itself a directory in the in-memory tree.
	dir := strings.TrimRight(filepath.ToSlash(name), "/")
	if dir == "" {
		dir = name
	}
	err := m.create(dir, func() *node { return m.node(fs.ModeDir | perm.Perm()) })
	if err != nil {
		return pathError("mkdir", name, err)
	}
	m.notify(name)
	return nil
}

func (m *Memory) Symlink(oldname, newname string) error {
	if oldname == "" || strings.IndexByte(oldname, 0) >= 0 {
		return &os.LinkError{Op: "symlink", Old: oldname, New: newname, Err: syscall.EINVAL}
	}
	err := m.create(newname, func() *node {
		n := m.node(fs.ModeSymlink | 0o777)
		n.target = filepath.ToSlash(oldname)
		return n
	})
	if err != nil {
		return &os.LinkError{Op: "symlink", Old: oldname, New: newname, Err: err}
	}
	m.notify(newname)
	return nil
}

func (m *Memory) create(name string, create func() *node) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	parent, base, n, err := m.find(name, false)
	if err != nil {
		return err
	}
	if n != nil {
		return syscall.EEXIST
	}
	parent.add(base, create())
	return nil
}

func (m *Memory) Remove(name string) error {
	entry, err := entryName(name, m.Lstat)
	if err != nil {
		return err
	}
	if err := m.remove(entry); err != nil {
		return pathError("remove", name, err)
	}
	m.notify(name)
	return nil
}

func (m *Memory) remove(name string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	parent, base, n, err := m.find(name, false)
	switch {
	case err != nil:
		return err
	case n == nil:
		return syscall.ENOENT
	case parent == nil:
		return syscall.EINVAL
	case len(n.entries) > 0:
		return syscall.ENOTEMPTY
	}
	parent.remove(base)
	return nil
}

func (m *Memory) Rename(oldname, newname string) error {
	from, err := entryName(oldname, m.Lstat)
	if err != nil {
		return err
	}
	to, err := entryName(newname, m.Lstat)
	if err != nil {
		return err
	}
	if err := m.rename(from, to); err != nil {
		return &os.LinkError{Op: "rename", Old: oldname, New: newname, Err: err}
	}
	m.notify(oldname, newname)
	return nil
}

func (m *Memory) rename(oldname, newname string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	from, oldbase, n, err := m.find(oldname, false)
	if err != nil {
		return err
	}
	if n == nil {
		return syscall.ENOENT
	}
	to, newbase, replaced, err := m.find(newname, false)
	if err != nil {
		return err
	}
	switch {
	case from == nil || to == nil || n.contains(to):
		return syscall.EINVAL // The root, or a directory into itself.
	case replaced == n:
		return nil
	case replaced == nil:
	case replaced.mode.IsDir() && !n.mode.IsDir():
		return syscall.EISDIR
	case !replaced.mode.IsDir() && n.mode.IsDir():
		return syscall.ENOTDIR
	case len(replaced.entries) > 0:
		return syscall.ENOTEMPTY
	}
	if replaced != nil {
		to.remove(newbase)
	}
	n.links++
	from.remove(oldbase)
	to.add(newbase, n)
	return nil
}

func (n *node) contains(other *node) bool {
	if n == other {
		return true
	}
	for _, entry := range n.entries {
		if entry.mode.IsDir() && entry.contains(other) {
			return true
		}
	}
	return false
}

func (m *Memory) Link(oldname, newname string) error {
	err := func() error {
		m.mu.Lock()
		defer m.mu.Unlock()
		n, err := m.existing(oldname, false)
		if err != nil {
			return err
		}
		if n.mode.IsDir() {
			return syscall.EPERM
		}
		parent, base, taken, err := m.find(newname, false)
		if err != nil {
			return err
		}
		if taken != nil {
			return syscall.EEXIST
		}
		n.links++
		parent.add(base, n)
		return nil
	}()
	if err != nil {
		return &os.LinkError{Op: "link", Old: oldname, New: newname, Err: err}
	}
	m.notify(newname)
	return nil
}

func (m *Memory) Readlink(name string) (string, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	n, err := m.existing(name, false)
	if err == nil && n.mode&fs.ModeSymlink == 0 {
		err = syscall.EINVAL
	}
	if err != nil {
		return "", pathError("readlink", name, err)
	}
	return n.target, nil
}

func (m *Memory) Chmod(name string, mode fs.FileMode) error {
	return m.update("chmod", name, func(n *node) { n.mode = n.mode.Type() | mode.Perm() })
}

func (m *Memory) Chtimes(name string, _, mtime time.Time) error {
	return m.update("chtimes", name, func(n *node) {
		if !mtime.IsZero() {
			n.modTime = mtime
		}
	})
}

func (m *Memory) update(op, name string, change func(*node)) error {
	m.mu.Lock()
	n, err := m.existing(name, true)
	if err == nil {
		change(n)
	}
	m.mu.Unlock()
	if err != nil {
		return pathError(op, name, err)
	}
	m.notify(name)
	return nil
}

// memoryInfo is a snapshot of a node.
type memoryInfo struct {
	name    string
	size    int64
	mode    fs.FileMode
	modTime time.Time
	node    *node
	links   int
}

func (n *node) info(name string) *memoryInfo {
	size := int64(len(n.data))
	if n.mode&fs.ModeSymlink != 0 {
		size = int64(len(n.target))
	}
	return &memoryInfo{name: name, size: size, mode: n.mode, modTime: n.modTime, node: n, links: n.links}
}

func (i *memoryInfo) Name() string       { return i.name }
func (i *memoryInfo) Size() int64        { return i.size }
func (i *memoryInfo) Mode() fs.FileMode  { return i.mode }
func (i *memoryInfo) ModTime() time.Time { return i.modTime }
func (i *memoryInfo) IsDir() bool        { return i.mode.IsDir() }
func (i *memoryInfo) Sys() any           { return nil }

// ID and Links are the inode number and link count of the file.
func (i *memoryInfo) ID() uint64 { return i.node.id }
func (i *memoryInfo) Links() int { return i.links }

func (i *memoryInfo) SameFile(other fs.FileInfo) bool {
	o, ok := other.(*memoryInfo)
	return ok && o.node == i.node
}

type memoryFile struct {
	fs   *Memory
	node *node
	name string

	reads, writes, appends bool

	// Guarded by the lock of fs.
	offset int64
	listed []fs.DirEntry
	closed bool
	dirty  bool
}

func (f *memoryFile) Name() string { return f.name }

// use runs an operation on the open file under the lock.
func (f *memoryFile) use(op string, allowed bool, operation func() error) error {
	f.fs.mu.Lock()
	defer f.fs.mu.Unlock()
	err := error(syscall.EBADF)
	switch {
	case f.closed:
		err = os.ErrClosed
	case allowed:
		err = operation()
	}
	if err == nil || err == io.EOF {
		return err
	}
	return pathError(op, f.name, err)
}

func (f *memoryFile) Close() error {
	dirty := false
	err := f.use("close", true, func() error {
		dirty, f.closed = f.dirty, true
		return nil
	})
	if dirty {
		f.fs.notify(f.name)
	}
	return err
}

func (f *memoryFile) Stat() (info fs.FileInfo, err error) {
	err = f.use("stat", true, func() error {
		info = f.node.info(pathpkg.Base(filepath.ToSlash(f.name)))
		return nil
	})
	return info, err
}

func (f *memoryFile) Read(p []byte) (n int, err error) {
	err = f.use("read", f.reads, func() error {
		n, err = f.readAt(p, f.offset)
		f.offset += int64(n)
		return err
	})
	return n, err
}

func (f *memoryFile) ReadAt(p []byte, offset int64) (n int, err error) {
	err = f.use("read", f.reads, func() error {
		n, err = f.readAt(p, offset)
		if err == nil && n < len(p) {
			err = io.EOF
		}
		return err
	})
	return n, err
}

func (f *memoryFile) readAt(p []byte, offset int64) (int, error) {
	switch {
	case f.node.mode.IsDir():
		return 0, syscall.EISDIR
	case offset < 0:
		return 0, syscall.EINVAL
	case len(p) == 0:
		return 0, nil
	case offset >= int64(len(f.node.data)):
		return 0, io.EOF
	}
	return copy(p, f.node.data[offset:]), nil
}

func (f *memoryFile) Write(p []byte) (n int, err error) {
	err = f.use("write", f.writes, func() error {
		if f.appends {
			f.offset = int64(len(f.node.data))
		}
		n, err = f.writeAt(p, f.offset)
		f.offset += int64(n)
		return err
	})
	return n, err
}

func (f *memoryFile) WriteAt(p []byte, offset int64) (n int, err error) {
	err = f.use("write", f.writes && !f.appends, func() error {
		if offset < 0 {
			return syscall.EINVAL
		}
		n, err = f.writeAt(p, offset)
		return err
	})
	return n, err
}

// A memory file is one contiguous byte slice, even for sparse writes. Bound
// both operations before adding offsets or converting lengths to int.
const maxMemoryFileSize = math.MaxInt32

func (f *memoryFile) writeAt(p []byte, offset int64) (int, error) {
	if len(p) == 0 {
		return 0, nil
	}
	if offset > maxMemoryFileSize-int64(len(p)) {
		return 0, syscall.EFBIG
	}
	if end := offset + int64(len(p)); end > int64(len(f.node.data)) {
		f.resize(end)
	}
	f.node.modTime, f.dirty = time.Now(), true
	return copy(f.node.data[offset:], p), nil
}

func (f *memoryFile) resize(size int64) {
	data := f.node.data
	if grow := size - int64(len(data)); grow > 0 {
		f.node.data = append(data, make([]byte, grow)...)
	} else {
		f.node.data = slices.Clip(data[:size])
	}
}

func (f *memoryFile) Truncate(size int64) error {
	return f.use("truncate", f.writes, func() error {
		if size < 0 {
			return syscall.EINVAL
		}
		if size > maxMemoryFileSize {
			return syscall.EFBIG
		}
		f.resize(size)
		f.node.modTime, f.dirty = time.Now(), true
		return nil
	})
}

func (f *memoryFile) Seek(offset int64, whence int) (position int64, err error) {
	err = f.use("seek", true, func() error {
		switch whence {
		case io.SeekStart:
		case io.SeekCurrent:
			offset += f.offset
		case io.SeekEnd:
			offset += int64(len(f.node.data))
		default:
			return syscall.EINVAL
		}
		if offset < 0 {
			return syscall.EINVAL
		}
		f.offset, f.listed, position = offset, nil, offset
		return nil
	})
	return position, err
}

func (f *memoryFile) Chmod(mode fs.FileMode) error {
	return f.use("chmod", true, func() error {
		f.node.mode, f.dirty = f.node.mode.Type()|mode.Perm(), true
		return nil
	})
}

func (f *memoryFile) Sync() error { return f.use("sync", true, func() error { return nil }) }

func (f *memoryFile) ReadDir(n int) (entries []fs.DirEntry, err error) {
	err = f.use("readdir", f.reads, func() error {
		if !f.node.mode.IsDir() {
			return syscall.ENOTDIR
		}
		if f.listed == nil {
			f.listed = make([]fs.DirEntry, 0, len(f.node.entries))
			for _, name := range slices.Sorted(maps.Keys(f.node.entries)) {
				f.listed = append(f.listed, fs.FileInfoToDirEntry(f.node.entries[name].info(name)))
			}
		}
		rest := f.listed[min(f.offset, int64(len(f.listed))):]
		if n > 0 {
			if len(rest) == 0 {
				return io.EOF
			}
			rest = rest[:min(n, len(rest))]
		}
		f.offset += int64(len(rest))
		entries = slices.Clone(rest)
		return nil
	})
	return entries, err
}
