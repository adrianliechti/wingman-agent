//go:build unix

package server

import (
	"os"
	"path/filepath"
	"testing"
)

func TestCopyPathInRootReadOnlyDirectory(test *testing.T) {
	dir := test.TempDir()
	src := filepath.Join(dir, "src")
	dst := filepath.Join(dir, "dst")

	if err := os.Mkdir(src, 0o755); err != nil {
		test.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(src, "file.txt"), []byte("hello"), 0o644); err != nil {
		test.Fatal(err)
	}
	if err := os.Chmod(src, 0o555); err != nil {
		test.Fatal(err)
	}
	test.Cleanup(func() {
		os.Chmod(src, 0o755)
		os.Chmod(dst, 0o755)
	})

	root, err := os.OpenRoot(dir)
	if err != nil {
		test.Fatal(err)
	}
	defer root.Close()

	info, err := root.Lstat("src")
	if err != nil {
		test.Fatal(err)
	}
	if err := copyPathInRoot(root, "src", "dst", info); err != nil {
		test.Fatal(err)
	}

	data, err := os.ReadFile(filepath.Join(dst, "file.txt"))
	if err != nil || string(data) != "hello" {
		test.Fatalf("copied file = %q, %v", data, err)
	}
	stat, err := os.Stat(dst)
	if err != nil {
		test.Fatal(err)
	}
	if got := stat.Mode().Perm(); got != 0o555 {
		test.Fatalf("copied directory mode = %v, want 0555", got)
	}
}
