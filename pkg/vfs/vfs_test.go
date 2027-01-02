package vfs

import (
	"errors"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"testing/fstest"
	"time"
)

// each runs a test on the computer, whose behavior is the reference, and in memory.
func each(t *testing.T, test func(t *testing.T, fsys FS, dir string)) {
	t.Run("host", func(t *testing.T) {
		dir, err := filepath.EvalSymlinks(t.TempDir())
		if err != nil {
			t.Fatal(err)
		}
		test(t, Host, dir)
	})
	t.Run("memory", func(t *testing.T) {
		fsys := NewMemory()
		if err := MkdirAll(fsys, "/work/space", 0o755); err != nil {
			t.Fatal(err)
		}
		test(t, fsys, "/work/space")
	})
}

func write(t *testing.T, fsys FS, name, content string) {
	t.Helper()
	if err := WriteFile(fsys, name, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

func content(t *testing.T, fsys FS, name string) string {
	t.Helper()
	data, err := ReadFile(fsys, name)
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

func TestFilesAndNames(t *testing.T) {
	each(t, func(t *testing.T, fsys FS, dir string) {
		at := func(name string) string { return filepath.Join(dir, name) }
		write(t, fsys, at("a/b/file"), "one")

		if err := fsys.Link(at("a/b/file"), at("linked")); err != nil {
			t.Fatal(err)
		}
		if err := fsys.Link(at("a/b/file"), at("linked")); !errors.Is(err, fs.ErrExist) {
			t.Errorf("link over a file = %v", err)
		}
		if err := fsys.Rename(at("linked"), at("renamed")); err != nil {
			t.Fatal(err)
		}
		if _, err := fsys.Stat(at("linked")); !errors.Is(err, fs.ErrNotExist) {
			t.Errorf("old name = %v", err)
		}
		a, _ := fsys.Stat(at("a/b/file"))
		b, _ := fsys.Stat(at("renamed"))
		other, _ := fsys.Stat(at("a"))
		if !SameFile(a, b) || SameFile(a, other) {
			t.Error("identity did not follow the link and the rename")
		}
		write(t, fsys, at("renamed"), "two, longer")
		if got := content(t, fsys, at("a/b/file")); got != "two, longer" {
			t.Errorf("other name of the file = %q", got)
		}

		if err := fsys.Remove(at("a")); err == nil {
			t.Error("removed a directory that is not empty")
		}
		if err := fsys.Mkdir(at("a"), 0o755); !errors.Is(err, fs.ErrExist) {
			t.Errorf("mkdir over a directory = %v", err)
		}
		if _, err := fsys.OpenFile(at("renamed"), os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600); !errors.Is(err, fs.ErrExist) {
			t.Errorf("exclusive create = %v", err)
		}
		if _, err := fsys.OpenFile(at("renamed/x"), os.O_CREATE|os.O_WRONLY, 0o600); err == nil {
			t.Error("created a file below a file")
		}
		if err := RemoveAll(fsys, at("a")); err != nil {
			t.Fatal(err)
		}
		if got := content(t, fsys, at("renamed")); got != "two, longer" {
			t.Errorf("file after its other name went = %q", got)
		}
		entries, err := ReadDir(fsys, dir)
		if err != nil || len(entries) != 1 || entries[0].Name() != "renamed" {
			t.Errorf("entries = %v, %v", entries, err)
		}

		stamp := time.Date(2020, 1, 2, 3, 4, 5, 0, time.UTC)
		if err := fsys.Chtimes(at("renamed"), stamp, stamp); err != nil {
			t.Fatal(err)
		}
		if info, _ := fsys.Stat(at("renamed")); !info.ModTime().Equal(stamp) {
			t.Errorf("time = %v", info.ModTime())
		}
		if err := fsys.Chmod(at("renamed"), 0o755); err != nil {
			t.Fatal(err)
		}
		if info, _ := fsys.Stat(at("renamed")); runtime.GOOS != "windows" && info.Mode() != 0o755 {
			t.Errorf("mode = %v", info.Mode())
		}
	})
}

func TestOpenFilePositions(t *testing.T) {
	each(t, func(t *testing.T, fsys FS, dir string) {
		name := filepath.Join(dir, "file")
		file, err := fsys.OpenFile(name, os.O_RDWR|os.O_CREATE, 0o644)
		if err != nil {
			t.Fatal(err)
		}
		_, _ = file.Write([]byte("hello world"))
		if _, err := file.WriteAt([]byte("J"), 0); err != nil {
			t.Fatal(err)
		}
		if at, err := file.Seek(-5, io.SeekEnd); at != 6 || err != nil {
			t.Fatalf("seek = %d, %v", at, err)
		}
		if rest, err := io.ReadAll(file); string(rest) != "world" || err != nil {
			t.Errorf("rest = %q, %v", rest, err)
		}
		if err := file.Truncate(5); err != nil {
			t.Fatal(err)
		}
		buf := make([]byte, 8)
		if n, err := file.ReadAt(buf, 1); n != 4 || err != io.EOF || string(buf[:n]) != "ello" {
			t.Errorf("read at 1 = %q, %v", buf[:n], err)
		}
		if err := file.Close(); err != nil {
			t.Fatal(err)
		}
		if _, err := file.Write([]byte("x")); !errors.Is(err, os.ErrClosed) {
			t.Errorf("write after close = %v", err)
		}

		log, err := fsys.OpenFile(name, os.O_WRONLY|os.O_APPEND, 0)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := log.Write([]byte("!")); err != nil {
			t.Fatal(err)
		}
		if _, err := log.Read(buf); err == nil {
			t.Error("read from a file opened to write")
		}
		log.Close()
		if got := content(t, fsys, name); got != "Jello!" {
			t.Errorf("content = %q", got)
		}
	})
}

func TestRootConfinesLinks(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("symbolic links need a privilege")
	}
	each(t, func(t *testing.T, fsys FS, dir string) {
		at := func(name string) string { return filepath.Join(dir, name) }
		write(t, fsys, at("in/real/file"), "inside")
		write(t, fsys, at("secret"), "outside")
		for name, target := range map[string]string{
			"in/dir": "real", "in/up": "..", "in/file": "../secret", "in/back": "real/../real/file",
			"in/absolute": at("in/real/file"), "in/dangling": "nowhere", "in/loop": "loop",
		} {
			if err := fsys.Symlink(target, at(name)); err != nil {
				t.Fatal(err)
			}
		}
		root, err := FromFS(fsys, at("in"))
		if err != nil {
			t.Fatal(err)
		}
		defer root.Close()

		for _, name := range []string{"real/file", "dir/file", "back", "real/../dir/./file"} {
			if got, err := root.ReadFile(name); string(got) != "inside" || err != nil {
				t.Errorf("read %s = %q, %v", name, got, err)
			}
		}
		for _, name := range []string{"../secret", "up/secret", "file", "absolute", at("in/real/file"), "loop", ""} {
			if got, err := root.ReadFile(name); err == nil {
				t.Errorf("read %s = %q", name, got)
			}
			if name == "loop" || name == "absolute" || name == "file" {
				continue // Without following it, the link itself is inside.
			}
			if err := root.Remove(name); err == nil {
				t.Errorf("removed %s", name)
			}
		}
		if info, err := root.Lstat("file"); err != nil || info.Mode()&fs.ModeSymlink == 0 {
			t.Errorf("lstat of a link = %v, %v", info, err)
		}
		if _, err := root.OpenFile("file", os.O_WRONLY|os.O_CREATE|os.O_TRUNC, 0o644); err == nil {
			t.Error("wrote through a link that leaves the root")
		}
		if got := content(t, fsys, at("secret")); got != "outside" {
			t.Errorf("secret = %q", got)
		}
		if err := root.MkdirAll("dir/new/deep", 0o755); err != nil {
			t.Error(err)
		}
		if info, err := fsys.Stat(at("in/real/new/deep")); err != nil || !info.IsDir() {
			t.Errorf("directory through a link = %v, %v", info, err)
		}
		if err := root.MkdirAll("up/escaped", 0o755); err == nil {
			t.Error("made a directory outside")
		}
		if err := root.MkdirAll(at("in/made"), 0o755); err == nil {
			t.Error("made a directory by its absolute path")
		}
		if err := root.RemoveDir("dir"); err == nil {
			t.Error("removed a link as a directory")
		}
		if err := root.RemoveDir("real/file"); err == nil {
			t.Error("removed a file as a directory")
		}
		if err := root.RemoveDir("real/new/deep"); err != nil {
			t.Error(err)
		}

		inner, err := root.OpenRoot("dir")
		if err != nil {
			t.Fatal(err)
		}
		if got, err := inner.ReadFile("file"); string(got) != "inside" || err != nil {
			t.Errorf("inner root = %q, %v", got, err)
		}
		if _, err := inner.ReadFile("../file"); err == nil {
			t.Error("inner root let .. out")
		}
		inner.Close()
		if _, err := inner.Stat("file"); !errors.Is(err, os.ErrClosed) {
			t.Errorf("closed root = %v", err)
		}

		resolved, err := EvalSymlinks(fsys, at("in/absolute"))
		if err != nil || resolved != at("in/real/file") {
			t.Errorf("resolved = %q, %v", resolved, err)
		}
		if got, err := ResolveExistingPrefix(fsys, at("in/dir/missing/file")); err != nil || got != at("in/real/missing/file") {
			t.Errorf("resolved prefix = %q, %v", got, err)
		}
		if _, err := ResolveExistingPrefix(fsys, at("in/dangling/file")); err == nil {
			t.Error("resolved through a dangling link")
		}
	})
}

func TestRootIsAnFS(t *testing.T) {
	fsys := NewMemory()
	write(t, fsys, "/work/a/one.txt", "1")
	write(t, fsys, "/work/two.txt", "22")
	root, err := FromFS(fsys, "/work")
	if err != nil {
		t.Fatal(err)
	}
	if err := fstest.TestFS(root.FS(), "a/one.txt", "two.txt"); err != nil {
		t.Error(err)
	}
}

func TestMemoryRenameDirectory(t *testing.T) {
	fsys := NewMemory()
	write(t, fsys, "/a/b/file", "x")
	if err := fsys.Rename("/a", "/a/b/c"); err == nil {
		t.Error("moved a directory into itself")
	}
	if err := fsys.Rename("/a/b", "/c"); err != nil {
		t.Fatal(err)
	}
	if got := content(t, fsys, "/c/file"); got != "x" {
		t.Errorf("file = %q", got)
	}
	if err := fsys.Rename("/c/file", "/a"); err == nil {
		t.Error("replaced a directory with a file")
	}
}

func TestMemoryReportsChanges(t *testing.T) {
	fsys := NewMemory()
	var changed []string
	fsys.OnChange(func(name string) {
		changed = append(changed, name)
		_, _ = fsys.Stat(name) // The lock is free.
	})
	write(t, fsys, "/a/file", "x")
	content(t, fsys, "/a/file")
	_ = fsys.Rename("/a/file", "/a/moved")
	_ = fsys.Remove("/a/moved")
	if got := strings.Join(changed, " "); got != "/a /a/file /a/file /a/file /a/moved /a/moved" {
		t.Errorf("changes = %s", got)
	}
}
