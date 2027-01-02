package vfs

import (
	"errors"
	"io"
	"io/fs"
	"math"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"testing/fstest"
	"time"
)

// each runs a test on the computer, whose behavior is the reference, and in memory.
func each(t *testing.T, test func(t *testing.T, fsys System, dir string)) {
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

func write(t *testing.T, fsys System, name, content string) {
	t.Helper()
	if err := WriteFile(fsys, name, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

func content(t *testing.T, fsys System, name string) string {
	t.Helper()
	data, err := ReadFile(fsys, name)
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

func TestFilesAndNames(t *testing.T) {
	each(t, func(t *testing.T, fsys System, dir string) {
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

		if err := fsys.Chmod(at("renamed"), 0o755); err != nil {
			t.Fatal(err)
		}
		if info, _ := fsys.Stat(at("renamed")); runtime.GOOS != "windows" && info.Mode() != 0o755 {
			t.Errorf("mode = %v", info.Mode())
		}
	})
}

func TestOpenFilePositions(t *testing.T) {
	each(t, func(t *testing.T, fsys System, dir string) {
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
	each(t, func(t *testing.T, fsys System, dir string) {
		if runtime.GOOS == "windows" && IsHost(fsys) {
			t.Skip("symbolic links need a privilege")
		}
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
		root, err := OpenRoot(fsys, at("in"))
		if err != nil {
			t.Fatal(err)
		}
		defer root.Close()

		for _, name := range []string{"real/file", "dir/file", "back"} {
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
		if info, err := fs.Lstat(root, "file"); err != nil || info.Mode()&fs.ModeSymlink == 0 {
			t.Errorf("lstat of a link = %v, %v", info, err)
		}
		if target, err := fs.ReadLink(root, "file"); err != nil || filepath.ToSlash(target) != "../secret" {
			t.Errorf("readlink = %q, %v", target, err)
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
		if err := root.Symlink("real/new/deep", "empty-link"); err != nil {
			t.Fatal(err)
		}
		for _, name := range []string{"empty-link", "empty-link/", "real/file", "dir/.", ".."} {
			if err := root.RemoveDir(name); err == nil {
				t.Errorf("removed %q as an empty directory", name)
			}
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

func TestRemoveDirResolvesParentLinksBeforeDotDot(t *testing.T) {
	each(t, func(t *testing.T, fsys System, dir string) {
		if runtime.GOOS == "windows" && IsHost(fsys) {
			t.Skip("symbolic links need a privilege")
		}
		root, err := OpenRoot(fsys, dir)
		if err != nil {
			t.Fatal(err)
		}
		defer root.Close()
		for _, name := range []string{"real/child", "real/empty", "empty"} {
			if err := root.MkdirAll(name, 0755); err != nil {
				t.Fatal(err)
			}
		}
		if err := root.Symlink("real/child", "link"); err != nil {
			t.Fatal(err)
		}
		if err := root.RemoveDir("link/../empty"); err != nil {
			t.Fatal(err)
		}
		if _, err := root.Stat("real/empty"); !errors.Is(err, fs.ErrNotExist) {
			t.Errorf("resolved directory was not removed: %v", err)
		}
		if _, err := root.Stat("empty"); err != nil {
			t.Errorf("removed the wrong directory: %v", err)
		}
	})
}

func TestRootIsAnFS(t *testing.T) {
	each(t, func(t *testing.T, fsys System, dir string) {
		root, err := OpenRoot(fsys, dir)
		if err != nil {
			t.Fatal(err)
		}
		defer root.Close()
		if !SameSystem(root.System(), fsys) || (NativeRoot(root) != nil) != IsHost(fsys) {
			t.Fatal("opened a root on the wrong filesystem")
		}
		if err := root.MkdirAll("a", 0755); err != nil {
			t.Fatal(err)
		}
		if err := root.WriteFile(filepath.Join("a", "one.txt"), []byte("1"), 0644); err != nil {
			t.Fatal(err)
		}
		if err := root.WriteFile("two.txt", []byte("22"), 0644); err != nil {
			t.Fatal(err)
		}
		if err := fstest.TestFS(root, "a/one.txt", "two.txt"); err != nil {
			t.Error(err)
		}

		// OpenFile retains os.Root names, including non-canonical paths.
		name := filepath.FromSlash("a/../a/./one.txt")
		file, err := root.OpenFile(name, os.O_RDONLY, 0)
		if err != nil {
			t.Fatal(err)
		}
		data, err := io.ReadAll(file)
		file.Close()
		if err != nil || string(data) != "1" {
			t.Errorf("native read = %q, %v", data, err)
		}

		invalid := []string{"", "/two.txt", "../two.txt", "a/../two.txt", "a//one.txt", "a/."}
		if runtime.GOOS == "windows" {
			invalid = append(invalid, filepath.Join("a", "one.txt"))
		}
		for _, name := range invalid {
			check := func(op string, err error) {
				t.Helper()
				if pe, ok := errors.AsType[*fs.PathError](err); !ok || pe.Path != name || !errors.Is(err, fs.ErrInvalid) {
					t.Errorf("%s(%q) = %v, want invalid path", op, name, err)
				}
			}
			f, err := root.Open(name)
			if f != nil {
				f.Close()
			}
			check("Open", err)
			_, err = fs.ReadFile(root, name)
			check("ReadFile", err)
			_, err = fs.ReadDir(root, name)
			check("ReadDir", err)
			_, err = fs.Stat(root, name)
			check("Stat", err)
			_, err = fs.Lstat(root, name)
			check("Lstat", err)
			_, err = fs.ReadLink(root, name)
			check("ReadLink", err)
		}
	})
}

func TestMemoryChtimes(t *testing.T) {
	files := NewMemory()
	write(t, files, "/file", "content")
	stamp := time.Date(2020, 1, 2, 3, 4, 5, 0, time.UTC)
	if err := files.Chtimes("/file", stamp, stamp); err != nil {
		t.Fatal(err)
	}
	if info, err := files.Stat("/file"); err != nil || !info.ModTime().Equal(stamp) {
		t.Errorf("file after changing timestamp = %v, %v", info, err)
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

func TestMemoryInvalidOffsets(t *testing.T) {
	files := NewMemory()
	f, err := files.OpenFile("/test", os.O_CREATE|os.O_RDWR, 0600)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	if _, err := f.Seek(0, 101); err == nil {
		t.Error("invalid whence accepted")
	}
	if _, err := f.Seek(math.MaxInt64, io.SeekStart); err != nil {
		t.Fatal(err)
	}
	if n, err := f.Write(nil); err != nil || n != 0 {
		t.Fatalf("empty write: %d, %v", n, err)
	}
	if _, err := f.Write([]byte("bad")); err == nil {
		t.Error("oversized write accepted")
	}
	if _, err := f.WriteAt([]byte("bad"), math.MaxInt64); err == nil {
		t.Error("oversized write at offset accepted")
	}
	if err := f.Truncate(math.MaxInt64); err == nil {
		t.Error("oversized truncate accepted")
	}
	if info, err := f.Stat(); err != nil || info.Size() != 0 {
		t.Fatalf("file changed: %v, %v", info, err)
	}
}

func TestVirtualRootCannotReplaceItself(t *testing.T) {
	files := NewMemory()
	if err := files.Mkdir("/root", 0755); err != nil {
		t.Fatal(err)
	}
	root, err := OpenRoot(files, "/root")
	if err != nil {
		t.Fatal(err)
	}
	defer root.Close()
	if err := root.MkdirAll("", 0755); err == nil {
		t.Error("accepted empty name")
	}
	if err := root.MkdirAll("dir/inner", 0755); err != nil {
		t.Fatal(err)
	}
	if err := root.Symlink("dir/inner", "link"); err != nil {
		t.Fatal(err)
	}
	if err := root.MkdirAll("link/../new", 0755); err != nil {
		t.Fatal(err)
	}
	if _, err := root.Stat("dir/new"); err != nil {
		t.Fatalf("did not resolve link before ..: %v", err)
	}
	if err := root.Rename(".", "other"); err == nil {
		t.Error("renamed root")
	}
	if err := root.Rename("dir", "dir/.."); err == nil {
		t.Error("replaced root")
	}
	if err := RemoveAll(files, "/root/."); err == nil {
		t.Error("removed contents of .")
	}
	if _, err := root.Stat("dir/new"); err != nil {
		t.Fatal(err)
	}
}

func TestPrivateTemporaryFiles(t *testing.T) {
	files := NewMemory()
	f, err := CreateTemp(files, "", "prefix-*.json")
	if err != nil {
		t.Fatal(err)
	}
	info, err := f.Stat()
	if err != nil {
		t.Fatal(err)
	}
	if info.Mode().Perm() != 0600 || filepath.Dir(f.Name()) != TempDir(files) || !strings.HasPrefix(info.Name(), "prefix-") || !strings.HasSuffix(info.Name(), ".json") {
		t.Fatalf("temporary file: %s %v", f.Name(), info.Mode())
	}
	if err := f.Close(); err != nil {
		t.Fatal(err)
	}
	if _, err := CreateTemp(files, "", "../escape"); err == nil {
		t.Error("accepted parent path in temporary filename")
	}
	if _, err := MkdirTemp(files, "", "../escape"); err == nil {
		t.Error("accepted parent path in temporary directory name")
	}
	if _, err := MkdirTemp(files, "/missing", "dir"); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("missing parent: %v", err)
	}
}

func TestVirtualMutationsResolveParentsButNeverTheFinalLink(t *testing.T) {
	files := NewMemory()
	if err := MkdirAll(files, "/root/real/empty/", 0755); err != nil {
		t.Fatal(err)
	}
	if err := files.Symlink("real/empty", "/root/link"); err != nil {
		t.Fatal(err)
	}
	root, err := OpenRoot(files, "/root")
	if err != nil {
		t.Fatal(err)
	}
	defer root.Close()
	for _, name := range []string{"link/", "link/.", "real/empty/.", "real/empty/../empty/."} {
		if err := root.Remove(name); err == nil {
			t.Fatalf("removed %q", name)
		}
		if err := files.Rename("/root/"+name, "/root/new"); err == nil {
			t.Fatalf("renamed %q", name)
		}
	}
	if err := MkdirAll(files, "/root/link/../project/child", 0755); err != nil {
		t.Fatal(err)
	}
	if _, err := root.Stat("real/project/child"); err != nil {
		t.Fatal(err)
	}
	if err := MkdirAll(files, "/root/project/child", 0755); err != nil {
		t.Fatal(err)
	}
	if err := RemoveAll(files, "/root/link/../project"); err != nil {
		t.Fatal(err)
	}
	if _, err := root.Stat("project/child"); err != nil {
		t.Fatalf("removed the wrong tree: %v", err)
	}
	if err := RemoveAll(files, "/root/missing/"); err != nil {
		t.Fatalf("missing directory: %v", err)
	}
	if err := RemoveAll(files, "/root/link/"); !errors.Is(err, fs.ErrInvalid) {
		t.Fatalf("trailing directory symlink: %v", err)
	}
	if target, err := files.Readlink("/root/link"); err != nil || filepath.ToSlash(target) != "real/empty" {
		t.Fatalf("link changed: %q, %v", target, err)
	}
	if _, err := root.Stat("real/empty"); err != nil {
		t.Fatal(err)
	}
}

func TestVirtualOpenRootRejectsRedirectedAncestor(t *testing.T) {
	files := NewMemory()
	for _, name := range []string{"/project/subdir", "/elsewhere/subdir"} {
		if err := MkdirAll(files, name, 0755); err != nil {
			t.Fatal(err)
		}
	}
	root, err := OpenRoot(files, "/project/subdir")
	if err != nil {
		t.Fatal(err)
	}
	defer root.Close()
	if err := files.Rename("/project", "/moved"); err != nil {
		t.Fatal(err)
	}
	if err := files.Symlink("/elsewhere", "/project"); err != nil {
		t.Fatal(err)
	}
	if f, err := root.OpenFile("data", os.O_CREATE|os.O_WRONLY, 0644); err == nil {
		f.Close()
		t.Fatal("open root followed a replacement symlink")
	}
	if _, err := files.Stat("/elsewhere/subdir/data"); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("unexpected write outside the opened root: %v", err)
	}
}

func TestPathRootRejectsReplacementDirectory(t *testing.T) {
	each(t, func(t *testing.T, fsys System, dir string) {
		if IsHost(fsys) && !pathOnlyHost {
			// Exercise a path-based provider even on hosts with directory handles.
			fsys = struct{ System }{fsys}
		}
		project := filepath.Join(dir, "project")
		file := filepath.Join(project, "file")
		empty := filepath.Join(project, "empty")
		write(t, fsys, file, "original")
		root, err := OpenRoot(fsys, project)
		if err != nil {
			t.Fatal(err)
		}
		defer root.Close()
		if err := fsys.Rename(project, filepath.Join(dir, "moved")); err != nil {
			t.Fatal(err)
		}
		write(t, fsys, file, "replacement")
		if err := fsys.Mkdir(empty, 0755); err != nil {
			t.Fatal(err)
		}
		if data, err := fs.ReadFile(root, "file"); err == nil || data != nil {
			t.Errorf("read from replacement: %q, %v", data, err)
		}
		if err := root.WriteFile("file", []byte("changed"), 0644); err == nil {
			t.Error("wrote to replacement")
		}
		if err := root.RemoveDir("empty"); err == nil {
			t.Error("removed directory in replacement")
		}
		if data := content(t, fsys, file); data != "replacement" {
			t.Errorf("replacement data = %q", data)
		}
		if _, err := fsys.Stat(empty); err != nil {
			t.Errorf("replacement directory lost a child: %v", err)
		}
	})
}
