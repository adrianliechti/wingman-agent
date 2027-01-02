package fs_test

import (
	"os"
	"testing"

	"github.com/adrianliechti/wingman-agent/pkg/vfs"
)

func createTestRoot(t *testing.T) (*vfs.Root, string, func()) {
	t.Helper()

	tmpDir, err := os.MkdirTemp("", "fs_test_*")

	if err != nil {
		t.Fatalf("failed to create temp dir: %v", err)
	}

	root, err := vfs.OpenRoot(vfs.Host, tmpDir)

	if err != nil {
		os.RemoveAll(tmpDir)
		t.Fatalf("failed to open root: %v", err)
	}

	cleanup := func() {
		root.Close()
		os.RemoveAll(tmpDir)
	}

	return root, tmpDir, cleanup
}

// createArgs is the edit call that creates a file (or fills an empty one).
func createArgs(path, content string) map[string]any {
	return map[string]any{"edits": []any{map[string]any{"file_path": path, "old_string": "", "new_string": content}}}
}
