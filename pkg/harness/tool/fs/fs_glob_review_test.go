package fs

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/adrianliechti/wingman-agent/pkg/vfs"
)

func globReviewRoot(t *testing.T, files ...string) *vfs.Root {
	t.Helper()
	root, err := vfs.OpenRoot(vfs.Host, t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { root.Close() })
	for _, path := range files {
		if err := root.MkdirAll(filepath.Dir(path), 0755); err != nil {
			t.Fatal(err)
		}
		if err := root.WriteFile(path, []byte("content"), 0644); err != nil {
			t.Fatal(err)
		}
	}
	return root
}

func TestGlobCancelledSearchWithoutMatches(t *testing.T) {
	root := globReviewRoot(t, "nested/file.txt")
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	_, err := GlobTool(root).Execute(ctx, map[string]any{"pattern": "**/*.missing"})
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("error = %v, want cancellation", err)
	}
}

type cancellingGlobContext struct {
	context.Context
	cancel context.CancelFunc
	checks int
}

func (c *cancellingGlobContext) Err() error {
	c.checks++
	if c.checks == 5 {
		c.cancel()
	}
	return c.Context.Err()
}

func TestGlobCancelsDuringTraversalWithoutMatches(t *testing.T) {
	root := globReviewRoot(t, "one/two/three/file.txt", "four/five/file.txt")
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	_, err := GlobTool(root).Execute(&cancellingGlobContext{Context: ctx, cancel: cancel}, map[string]any{"pattern": "**/*.missing"})
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("error = %v, want cancellation", err)
	}
}

func TestGlobDoesNotHideUnreadableDirectories(t *testing.T) {
	root := globReviewRoot(t, "restricted/file.txt", "visible.txt")
	if err := root.Chmod("restricted", 0); err != nil {
		t.Fatal(err)
	}
	defer root.Chmod("restricted", 0755)
	if _, err := os.ReadDir(filepath.Join(root.Name(), "restricted")); err == nil {
		t.Skip("directory permissions are not enforced")
	}
	_, err := GlobTool(root).Execute(t.Context(), map[string]any{"pattern": "**/*.txt"})
	if !errors.Is(err, os.ErrPermission) {
		t.Fatalf("error = %v, want permission error", err)
	}
}

func TestGlobExplicitRelativeDepthAndLiteralSpaces(t *testing.T) {
	root := globReviewRoot(t, "file.txt", "nested/file.txt", " report.txt")
	for _, tc := range []struct{ pattern, want string }{
		{"./file.txt", "file.txt"},
		{"././file.txt", "file.txt"},
		{" report.txt", " report.txt"},
	} {
		result, err := GlobTool(root).Execute(t.Context(), map[string]any{"pattern": tc.pattern})
		if err != nil || result.Content.Text() != tc.want {
			t.Fatalf("%q: %q, %v; want %q", tc.pattern, result.Content.Text(), err, tc.want)
		}
	}
}

func TestGlobPathIsLiteral(t *testing.T) {
	for _, directory := range []string{"[draft]", "{one,two}", "space dir"} {
		t.Run(directory, func(t *testing.T) {
			want := filepath.Join(directory, "file.txt")
			root := globReviewRoot(t, want, "other/file.txt")
			result, err := GlobTool(root).Execute(t.Context(), map[string]any{"path": directory, "pattern": "*.txt"})
			if err != nil || result.Content.Text() != want {
				t.Fatalf("result = %q, %v; want %q", result.Content.Text(), err, want)
			}
		})
	}
}

func TestGlobAbsolutePatternsPreserveDepth(t *testing.T) {
	root := globReviewRoot(t, "src/file.txt", "src/nested/file.txt")
	for _, pattern := range []string{"*.txt", "file.txt"} {
		result, err := GlobTool(root).Execute(t.Context(), map[string]any{"pattern": filepath.Join(root.Name(), "src", pattern)})
		if err != nil || result.Content.Text() != filepath.Join("src", "file.txt") {
			t.Fatalf("%s: %q, %v", pattern, result.Content.Text(), err)
		}
	}

	missing, err := GlobTool(root).Execute(t.Context(), map[string]any{"pattern": filepath.Join(root.Name(), "missing", "*.txt")})
	if err != nil || missing.Content.Text() != "No files found" {
		t.Fatalf("missing literal directory in absolute pattern: %q, %v", missing.Content.Text(), err)
	}
}

func TestGlobAbsoluteAndHomePatternsWithMetacharacterRoot(t *testing.T) {
	base := t.TempDir()
	wsDir := filepath.Join(base, "[workspace]")
	if err := os.MkdirAll(filepath.Join(wsDir, "src"), 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(wsDir, "src", "file.txt"), []byte("content"), 0644); err != nil {
		t.Fatal(err)
	}
	root, err := vfs.OpenRoot(vfs.Host, wsDir)
	if err != nil {
		t.Fatal(err)
	}
	defer root.Close()

	result, err := GlobTool(root).Execute(t.Context(), map[string]any{"pattern": filepath.Join(wsDir, "src", "*.txt")})
	if err != nil || result.Content.Text() != filepath.Join("src", "file.txt") {
		t.Fatalf("metacharacter workspace root: %q, %v", result.Content.Text(), err)
	}

	t.Setenv("HOME", base)
	t.Setenv("USERPROFILE", base)
	homeResult, err := GlobTool(root).Execute(t.Context(), map[string]any{"pattern": "~/[workspace]/src/*.txt"})
	if err != nil || homeResult.Content.Text() != filepath.Join("src", "file.txt") {
		t.Fatalf("home-relative pattern: %q, %v", homeResult.Content.Text(), err)
	}
}

func TestGlobLiteralPrefixesCannotBypassVCSFilter(t *testing.T) {
	root := globReviewRoot(t, ".git/objects/blob.txt", "src/.svn/entries.txt", "visible.txt")
	for _, pattern := range []string{".git/objects/*", ".git/objects/blob.txt", "src/.svn/**/*.txt", filepath.Join(root.Name(), ".git", "objects", "*.txt")} {
		result, err := GlobTool(root).Execute(t.Context(), map[string]any{"pattern": pattern})
		if err != nil || result.Content.Text() != "No files found" {
			t.Fatalf("%s: %q, %v", pattern, result.Content.Text(), err)
		}
	}
}

func TestGlobExcludesMatchedSymlinks(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("symlinks may require elevated privileges")
	}
	root := globReviewRoot(t, "real/file.txt")
	for name, target := range map[string]string{"link.txt": "real/file.txt", "linked": "real", "dangling.txt": "missing"} {
		if err := root.Symlink(target, name); err != nil {
			t.Fatal(err)
		}
	}
	for _, pattern := range []string{"**/*", "*.txt", "link.txt", "linked/file.txt", "linked/*.txt"} {
		result, err := GlobTool(root).Execute(t.Context(), map[string]any{"pattern": pattern})
		if err != nil {
			t.Fatal(err)
		}
		if strings.Contains(result.Content.Text(), "link") {
			t.Fatalf("%s returned links: %s", pattern, result.Content.Text())
		}
	}
	result, err := GlobTool(root).Execute(t.Context(), map[string]any{"path": "linked", "pattern": "*.txt"})
	if err != nil || result.Content.Text() != filepath.Join("linked", "file.txt") {
		t.Fatalf("explicit linked path: %q, %v", result.Content.Text(), err)
	}
}

func TestGlobStablePaginationAndUniqueResults(t *testing.T) {
	root := globReviewRoot(t)
	stamp := time.Now().Add(-time.Hour)
	const count = 320
	nameFor := func(i int) string { return fmt.Sprintf("f%03d-%s.txt", i, strings.Repeat("x", 160)) }
	for i := range count {
		name := nameFor(i)
		if err := root.WriteFile(name, nil, 0644); err != nil {
			t.Fatal(err)
		}
		if err := os.Chtimes(filepath.Join(root.Name(), name), stamp, stamp); err != nil {
			t.Fatal(err)
		}
	}
	skip := 0
	for skip < count {
		result, err := GlobTool(root).Execute(t.Context(), map[string]any{"pattern": "{*.txt,**/*.txt}", "skip": skip})
		if err != nil {
			t.Fatal(err)
		}
		output := result.Content.Text()
		recursive, err := GlobTool(root).Execute(t.Context(), map[string]any{"pattern": "*.txt", "skip": skip})
		if err != nil || recursive.Content.Text() != output {
			t.Fatalf("recursive basename page differs from brace expansion at skip %d: %v", skip, err)
		}
		paths, notice, more := strings.Cut(output, "\n[Results truncated; continue with skip: ")
		lines := strings.Split(paths, "\n")
		if len(output) > DefaultMaxBytes || (skip == 0 && (len(lines) <= 100 || !more)) {
			t.Fatalf("page at %d: %d paths, %d bytes, more=%v", skip, len(lines), len(output), more)
		}
		for _, line := range lines {
			if line != nameFor(skip) {
				t.Fatalf("unexpected path at %d: %q", skip, line)
			}
			skip++
		}
		if more != (skip < count) || more && notice != fmt.Sprintf("%d]", skip) {
			t.Fatalf("bad continuation at %d: %q", skip, notice)
		}
	}
}

func TestGlobSkipsReplacedDirectory(t *testing.T) {
	root := globReviewRoot(t, "a.txt", "sub/original.txt", ".git/private.txt")
	f := globSearchFS{guardedSearchFS: guardedSearchFS{root: root}, ctx: t.Context()}
	var visited []string
	err := f.walk("**/*.txt", func(p string, _ fs.DirEntry) error {
		visited = append(visited, p)
		if p == "a.txt" {
			// The root has been listed, but the walk has yet to enter sub.
			if err := root.Rename("sub", "old"); err != nil {
				return err
			}
			return root.Rename(".git", "sub")
		}
		return nil
	})
	if err != nil || len(visited) != 1 || visited[0] != "a.txt" {
		t.Fatalf("visited %v, err = %v", visited, err)
	}
}

func BenchmarkGlobRecursiveBasename(b *testing.B) {
	root, err := vfs.OpenRoot(vfs.Host, b.TempDir())
	if err != nil {
		b.Fatal(err)
	}
	defer root.Close()
	for i := range 16 {
		dir := fmt.Sprintf("branch%d", i)
		for range 8 {
			dir = filepath.Join(dir, "nested")
			if err := root.MkdirAll(dir, 0o755); err != nil {
				b.Fatal(err)
			}
			if err := root.WriteFile(filepath.Join(dir, "file.go"), nil, 0o644); err != nil {
				b.Fatal(err)
			}
		}
	}
	glob := GlobTool(root)
	args := map[string]any{"pattern": "*.go"}
	for b.Loop() {
		if _, err := glob.Execute(b.Context(), args); err != nil {
			b.Fatal(err)
		}
	}
}
