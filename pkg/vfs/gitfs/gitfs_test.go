package gitfs

import (
	"errors"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"testing"

	"github.com/adrianliechti/wingman-agent/pkg/vfs"

	"github.com/go-git/go-billy/v6"
	"github.com/go-git/go-billy/v6/util"
)

// each runs test in an empty directory "in" of every kind of root. The disk
// behind a type of its own gets the one that vfs makes for any filesystem.
func each(t *testing.T, test func(t *testing.T, fsys vfs.System, dir string)) {
	t.Run("host", func(t *testing.T) { test(t, vfs.Host, t.TempDir()) })
	t.Run("other", func(t *testing.T) { test(t, struct{ vfs.System }{vfs.Host}, t.TempDir()) })
	t.Run("memory", func(t *testing.T) { test(t, vfs.NewMemory(), filepath.FromSlash("/tmp/test")) })
}

func open(t *testing.T, fsys vfs.System, dir string) billy.Filesystem {
	t.Helper()
	if err := vfs.MkdirAll(fsys, dir, 0o755); err != nil {
		t.Fatal(err)
	}
	root, err := vfs.OpenRoot(fsys, dir)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { root.Close() })
	return New(root)
}

func read(t *testing.T, files billy.Filesystem, name string) string {
	t.Helper()
	data, err := util.ReadFile(files, name)
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

func TestNames(t *testing.T) {
	each(t, func(t *testing.T, fsys vfs.System, dir string) {
		root := filepath.Join(dir, "in")
		files := open(t, fsys, root)
		if files.Root() != root {
			t.Errorf("root = %q", files.Root())
		}
		// A file appears with its directory.
		file, err := files.Create("a/b/file")
		if err != nil {
			t.Fatal(err)
		}
		if want := filepath.FromSlash("a/b/file"); file.Name() != want {
			t.Errorf("name = %q, want %q", file.Name(), want)
		}
		if _, err := io.WriteString(file, "content"); err != nil {
			t.Error(err)
		}
		if err := file.Close(); err != nil {
			t.Error(err)
		}
		for _, name := range []string{"a/b/file", "/a/b/file", "a/../../a/b/file", filepath.Join(root, "a", "b", "file")} {
			if got := read(t, files, name); got != "content" {
				t.Errorf("%s = %q", name, got)
			}
		}
		for _, name := range []string{"", ".", "/", "..", root} {
			entries, err := files.ReadDir(name)
			if err != nil || len(entries) != 1 || entries[0].Name() != "a" {
				t.Errorf("list %q = %v, %v", name, entries, err)
			}
			if info, err := files.Stat(name); err != nil || !info.IsDir() {
				t.Errorf("stat %q = %v, %v", name, info, err)
			}
			if err := files.Remove(name); !errors.Is(err, billy.ErrBaseDirCannotBeRemoved) {
				t.Errorf("remove %q = %v", name, err)
			}
			if err := files.Rename(name, "other"); !errors.Is(err, billy.ErrBaseDirCannotBeRenamed) {
				t.Errorf("rename %q = %v", name, err)
			}
		}
		if _, err := files.Open("missing"); !errors.Is(err, fs.ErrNotExist) {
			t.Errorf("missing = %v", err)
		}
	})
}

func TestTemporaryFile(t *testing.T) {
	each(t, func(t *testing.T, fsys vfs.System, dir string) {
		files := open(t, fsys, dir)
		file, err := files.TempFile("objects", "pack")
		if err != nil {
			t.Fatal(err)
		}
		if _, err := io.WriteString(file, "packed"); err != nil {
			t.Error(err)
		}
		file.Close()
		if err := files.Rename(file.Name(), "objects/new/final"); err != nil {
			t.Fatal(err)
		}
		if got := read(t, files, "objects/new/final"); got != "packed" {
			t.Errorf("renamed file = %q", got)
		}
		if _, err := files.Lstat(file.Name()); !errors.Is(err, fs.ErrNotExist) {
			t.Errorf("temporary file = %v", err)
		}
		if err := files.(billy.Chmod).Chmod("objects/new/final", 0o444); err != nil {
			t.Error(err)
		}
		if info, err := files.Stat("objects/new/final"); err != nil || info.Mode().Perm()&0o222 != 0 {
			t.Errorf("read-only file = %v, %v", info, err)
		}
	})
}

func TestStaysInside(t *testing.T) {
	each(t, func(t *testing.T, fsys vfs.System, dir string) {
		files := open(t, fsys, filepath.Join(dir, "in"))
		if err := vfs.WriteFile(fsys, filepath.Join(dir, "secret"), []byte("secret"), 0o644); err != nil {
			t.Fatal(err)
		}
		if err := files.Symlink("../secret", "links/out"); err != nil {
			t.Skip("no symbolic links:", err)
		}
		if err := files.Symlink("..", "up"); err != nil {
			t.Fatal(err)
		}
		if target, err := files.Readlink("links/out"); err != nil || target != "../secret" {
			t.Errorf("link = %q, %v", target, err)
		}
		if info, err := files.Lstat("links/out"); err != nil || info.Mode()&fs.ModeSymlink == 0 {
			t.Errorf("link = %v, %v", info, err)
		}
		// "links/out" leads to "secret" inside, which does not exist.
		if _, err := files.Open("links/out"); err == nil {
			t.Error("read through a link that points nowhere")
		}
		if _, err := files.Open("up/secret"); err == nil {
			t.Error("read outside through a link")
		}
		if _, err := files.OpenFile("up/new", os.O_CREATE|os.O_WRONLY, 0o644); err == nil {
			t.Error("wrote outside through a link")
		}
		if _, err := files.Chroot("up"); err == nil {
			t.Error("changed the root to one outside")
		}

		inner, err := files.Chroot("deep/inner")
		if err != nil {
			t.Fatal(err)
		}
		if want := filepath.Join(dir, "in", "deep", "inner"); inner.Root() != want {
			t.Errorf("inner root = %q, want %q", inner.Root(), want)
		}
		if err := util.WriteFile(inner, "../file", []byte("x"), 0o644); err != nil {
			t.Fatal(err)
		}
		if got := read(t, files, "deep/inner/file"); got != "x" {
			t.Errorf("file of the inner root = %q", got)
		}
	})
}
