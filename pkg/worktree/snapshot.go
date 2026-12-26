package worktree

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"sort"
	"strings"

	toolfs "github.com/adrianliechti/wingman-agent/pkg/harness/tool/fs"
	"github.com/go-git/go-git/v6/config"
	"github.com/go-git/go-git/v6/plumbing"
	"github.com/go-git/go-git/v6/plumbing/filemode"
	"github.com/go-git/go-git/v6/plumbing/format/gitignore"
	"github.com/go-git/go-git/v6/plumbing/object"
	"github.com/go-git/go-git/v6/utils/convert"
)

const maxUntracked = 256 << 20

type fileSet map[string]entry

type indexFile struct {
	entry
	skip bool
}

// Match the repository settings used by go-git's Add and Checkout. A clean
// checkout must not turn into a change to every file on CRLF filesystems.
func (r *repository) clean(data []byte) []byte {
	if (r.autoCRLF == "true" || r.autoCRLF == "input") && bytes.Contains(data, []byte("\r\n")) {
		if stat, _ := convert.GetStat(bytes.NewReader(data)); !stat.IsBinary() {
			return bytes.ReplaceAll(data, []byte("\r\n"), []byte("\n"))
		}
	}
	return data
}

func (r *repository) worktreeBytes(data []byte) []byte {
	if r.autoCRLF != "true" {
		return data
	}
	stat, _ := convert.GetStat(bytes.NewReader(data))
	if stat.IsBinary() || stat.LoneLF == 0 {
		return data
	}
	var out bytes.Buffer
	_, _ = convert.NewCRLFWriter(&out).Write(data)
	return out.Bytes()
}

func (r *repository) mode(mode os.FileMode, staged entry) (filemode.FileMode, error) {
	if mode.IsRegular() && !r.fileMode {
		if staged.regular() {
			return staged.mode, nil
		}
		return filemode.Regular, nil
	}
	return filemode.NewFromOSFileMode(mode)
}

func (r *repository) treeFiles(ctx context.Context, revision string) (fileSet, error) {
	tree, err := r.tree(revision)
	if err != nil {
		return nil, err
	}
	files := fileSet{}
	walker := object.NewTreeWalker(tree, true, nil)
	defer walker.Close()
	for {
		name, e, err := walker.Next()
		if err == io.EOF {
			return files, nil
		}
		if err != nil {
			return nil, err
		}
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		if e.Mode != filemode.Dir {
			files[name] = entry{e.Mode, e.Hash}
		}
	}
}

// writeTree builds trees from the leaves up. Neither a snapshot nor a partial
// application writes the index or advances a branch.
func (r *repository) writeTree(ctx context.Context, files fileSet) (string, error) {
	dirs := map[string][]object.TreeEntry{".": nil}
	for name, e := range files {
		if name == "." || !fs.ValidPath(name) {
			return "", fmt.Errorf("invalid tree path %q", name)
		}
		dir := path.Dir(name)
		dirs[dir] = append(dirs[dir], object.TreeEntry{Name: path.Base(name), Mode: e.mode, Hash: e.hash})
		for parent := path.Dir(dir); parent != "."; parent = path.Dir(parent) {
			if _, ok := dirs[parent]; ok {
				break
			}
			dirs[parent] = nil
		}
	}
	var order []string
	for dir := range dirs {
		if dir != "." {
			order = append(order, dir)
		}
	}
	sort.Sort(sort.Reverse(sort.StringSlice(order)))
	for _, dir := range append(order, ".") {
		if err := ctx.Err(); err != nil {
			return "", err
		}
		if _, ok := files[dir]; ok {
			return "", fmt.Errorf("cannot store %s as a file and directory", dir)
		}
		entries := dirs[dir]
		sort.Sort(object.TreeEntrySorter(entries))
		hash, err := r.store(&object.Tree{Entries: entries})
		if err != nil {
			return "", err
		}
		if dir == "." {
			return hash.String(), nil
		}
		parent := path.Dir(dir)
		dirs[parent] = append(dirs[parent], object.TreeEntry{Name: path.Base(dir), Mode: filemode.Dir, Hash: hash})
	}
	return "", errors.New("missing root tree")
}

// Repository excludes have lower priority than per-directory .gitignore
// files. A linked checkout shares its info/exclude with the main checkout.
func (r *repository) ignores(ctx context.Context, root *os.Root) (*toolfs.Gitignore, error) {
	home, _ := os.UserHomeDir()
	dir := os.Getenv("XDG_CONFIG_HOME")
	if dir == "" {
		dir = filepath.Join(home, ".config")
	}
	global := filepath.Join(dir, "git", "ignore")
	if cfg, err := config.LoadConfig(config.GlobalScope); err == nil {
		if name := cfg.Raw.Section("core").Option("excludesfile"); name != "" {
			if after, ok := strings.CutPrefix(name, "~/"); ok {
				name = filepath.Join(home, after)
			}
			global = name
		}
	}
	patterns, err := toolfs.ReadIgnoreFile(ctx, os.DirFS(filepath.Dir(global)), filepath.Base(global), nil)
	if err != nil {
		return nil, err
	}
	local, err := toolfs.ReadIgnoreFile(ctx, os.DirFS(r.state.CommonDir), "info/exclude", nil)
	if err != nil {
		return nil, err
	}
	return toolfs.NewGitignore(ctx, root.FS(), append(patterns, local...)...), nil
}

// walkFiles ignores nested repositories and never descends through symlinks.
// Supplying include visits only ignored files requested by .worktreeinclude.
func (r *repository) walkFiles(ctx context.Context, root *os.Root, tracked map[string]indexFile, include gitignore.Matcher, visit func(string, fs.DirEntry) error) error {
	ignore, err := r.ignores(ctx, root)
	if err != nil {
		return err
	}
	dirs := map[string]bool{}
	for name := range tracked {
		for dir := path.Dir(name); dir != "." && !dirs[dir]; dir = path.Dir(dir) {
			dirs[dir] = true
		}
	}
	return fs.WalkDir(root.FS(), ".", func(name string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if err := ctx.Err(); err != nil || name == "." {
			return err
		}
		if strings.EqualFold(d.Name(), ".git") || tracked[name].mode == filemode.Submodule {
			if d.IsDir() {
				return fs.SkipDir
			}
			return nil
		}
		ignored := false
		if !tracked[name].exists() && !dirs[name] {
			ignored, err = ignore.Ignored(name, d.IsDir())
			if err != nil {
				return err
			}
		}
		if d.IsDir() {
			if ignored && include == nil {
				return fs.SkipDir
			}
			if _, err := root.Lstat(filepath.Join(name, ".git")); err == nil {
				return fs.SkipDir
			} else if !os.IsNotExist(err) {
				return err
			}
			return nil
		}
		if include != nil {
			if !ignored || !include.Match(strings.Split(name, "/"), false) {
				return nil
			}
		} else if ignored {
			return nil
		}
		if !d.Type().IsRegular() && d.Type()&os.ModeSymlink == 0 {
			return nil
		}
		return visit(name, d)
	})
}

func (r *repository) tracked() (map[string]indexFile, error) {
	idx, err := r.repo.Storer.Index()
	if err != nil {
		return nil, err
	}
	tracked := make(map[string]indexFile, len(idx.Entries))
	for _, e := range idx.Entries {
		if e.Name == "." || !fs.ValidPath(e.Name) || !filepath.IsLocal(filepath.FromSlash(e.Name)) {
			return nil, fmt.Errorf("invalid index path %q", e.Name)
		}
		if e.Stage != 0 {
			return nil, fmt.Errorf("resolve the Git conflict in %s first", e.Name)
		}
		tracked[e.Name] = indexFile{entry{e.Mode, e.Hash}, e.SkipWorktree}
	}
	return tracked, nil
}

func (r *repository) snapshotTree(ctx context.Context) (string, error) {
	tracked, err := r.tracked()
	if err != nil {
		return "", err
	}
	root, err := os.OpenRoot(r.state.Root)
	if err != nil {
		return "", err
	}
	defer root.Close()
	files := fileSet{}
	for name, e := range tracked {
		if e.mode == filemode.Submodule || e.skip {
			files[name] = e.entry
		}
	}
	var total int64
	var names []string
	err = r.walkFiles(ctx, root, tracked, nil, func(name string, d fs.DirEntry) error {
		if !tracked[name].exists() {
			info, err := d.Info()
			if err != nil {
				return err
			}
			total += info.Size()
			if total > maxUntracked {
				return fmt.Errorf("untracked files exceed the %d MB a worktree carries over at %s. Ignore or commit them first", maxUntracked>>20, name)
			}
		}
		names = append(names, name)
		return nil
	})
	if err != nil {
		return "", err
	}
	hasher := plumbing.NewHasher(plumbing.NewHash(r.state.Head).Format(), plumbing.BlobObject, 0)
	buf := make([]byte, 64<<10)
	// The walk visits siblings together. Reusing a bounded directory handle
	// avoids resolving the full path again for every stat and open.
	parent, dir := ".", root
	defer func() {
		if dir != nil && dir != root {
			dir.Close()
		}
	}()
	for _, name := range names {
		if err := ctx.Err(); err != nil {
			return "", err
		}
		if next := path.Dir(name); next != parent {
			if dir != root {
				dir.Close()
			}
			parent, dir = next, root
			if next != "." {
				dir, err = root.OpenRoot(filepath.FromSlash(next))
				if err != nil {
					return "", err
				}
			}
		}
		e, err := r.fileEntry(dir, path.Base(name), tracked[name].entry, hasher, buf, nil)
		if err != nil {
			return "", fmt.Errorf("snapshot %s: %w", name, err)
		}
		files[name] = e
	}
	return r.writeTree(ctx, files)
}

// fileEntry hashes the normalized bytes for Git. Snapshots also store new
// blobs. A read-only review supplies a writer for the raw bytes instead, so
// even changes to line endings invalidate a stale preview.
func (r *repository) fileEntry(dir *os.Root, name string, staged entry, hasher plumbing.Hasher, buf []byte, review io.Writer) (entry, error) {
	info, err := dir.Lstat(name)
	if err != nil {
		return entry{}, err
	}
	mode, err := r.mode(info.Mode(), staged)
	if err != nil {
		return entry{}, err
	}
	var src io.ReadSeeker
	size := info.Size()
	normalize := false
	switch mode {
	case filemode.Symlink:
		target, err := dir.Readlink(name)
		if err != nil {
			return entry{}, err
		}
		size, src = int64(len(target)), strings.NewReader(target)
	case filemode.Regular, filemode.Executable, filemode.Deprecated:
		file, err := dir.Open(name)
		if err != nil {
			return entry{}, err
		}
		defer file.Close()
		src = file
		if r.autoCRLF == "true" || r.autoCRLF == "input" {
			stat, err := convert.GetStat(file)
			if err != nil {
				return entry{}, err
			}
			if _, err := file.Seek(0, io.SeekStart); err != nil {
				return entry{}, err
			}
			if stat.CRLF > 0 && !stat.IsBinary() {
				normalize = true
				size -= int64(stat.CRLF)
			}
		}
	default:
		return entry{}, fmt.Errorf("unexpected mode %s", mode)
	}

	// Hash the actual bytes even when size and mtime match the index. Only
	// new blobs need a second pass, with bounded memory even for large files.
	copyBlob := func(w io.Writer) error {
		hasher.Reset(plumbing.BlobObject, size)
		if w == nil {
			w = hasher
		} else {
			w = io.MultiWriter(hasher, w)
		}
		if normalize {
			w = convert.NewLFWriter(w)
		}
		if review != nil {
			w = io.MultiWriter(w, review)
		}
		n, err := io.CopyBuffer(w, struct{ io.Reader }{src}, buf)
		if err == nil && n != info.Size() && mode != filemode.Symlink {
			return errors.New("file size changed during snapshot")
		}
		return err
	}
	if err := copyBlob(nil); err != nil {
		return entry{}, err
	}
	hash := hasher.Sum()
	if review == nil && hash != staged.hash && r.repo.Storer.HasEncodedObject(hash) != nil {
		if _, err := src.Seek(0, io.SeekStart); err != nil {
			return entry{}, err
		}
		writer, err := r.repo.Storer.RawObjectWriter(plumbing.BlobObject, size)
		if err != nil {
			return entry{}, err
		}
		if err := errors.Join(copyBlob(writer), writer.Close()); err != nil {
			return entry{}, err
		}
		if hasher.Sum() != hash {
			return entry{}, errors.New("file changed during snapshot")
		}
	}
	return entry{mode, hash}, nil
}
