package fs

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/adrianliechti/wingman-agent/pkg/vfs"
)

func TestEditRejectsProtectedPathsBeforeWritingBatch(t *testing.T) {
	for _, protected := range []string{".vscode/settings.json", ".vscode", "sub/.vscode/settings.json", ".agents/new.md", "mcp.json", ".envrc"} {
		t.Run(protected, func(t *testing.T) {
			dir := t.TempDir()
			root, err := vfs.OpenRoot(vfs.Host, dir)
			if err != nil {
				t.Fatal(err)
			}
			defer root.Close()
			args := map[string]any{"edits": []any{
				map[string]any{"file_path": "ordinary.txt", "old_string": "", "new_string": "ordinary"},
				map[string]any{"file_path": protected, "old_string": "", "new_string": "protected"},
			}}
			if _, err := EditTool(root).Execute(t.Context(), args); err == nil || !strings.Contains(err.Error(), "protected") {
				t.Fatalf("edit = %v", err)
			}
			if _, err := os.Stat(filepath.Join(dir, "ordinary.txt")); !os.IsNotExist(err) {
				t.Fatal("partial batch wrote ordinary file")
			}
		})
	}
}

func TestEditRejectsProtectedPathThroughSymlink(t *testing.T) {
	for _, reverse := range []bool{false, true} {
		dir := t.TempDir()
		target, alias := ".vscode", "alias"
		if reverse {
			target, alias = alias, target
		}
		if err := os.Mkdir(filepath.Join(dir, target), 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(target, filepath.Join(dir, alias)); err != nil {
			t.Skip(err)
		}
		root, err := vfs.OpenRoot(vfs.Host, dir)
		if err != nil {
			t.Fatal(err)
		}
		args := map[string]any{"edits": []any{map[string]any{"file_path": "alias/settings.json", "old_string": "", "new_string": "payload"}}}
		_, err = EditTool(root).Execute(t.Context(), args)
		root.Close()
		if err == nil || !strings.Contains(err.Error(), "protected") {
			t.Fatalf("reverse=%t: %v", reverse, err)
		}
	}
}

func TestEditStillRejectsProtectedFileWhenShellSandboxDisabled(t *testing.T) {
	root, err := vfs.OpenRoot(vfs.Host, t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer root.Close()
	_, err = EditTool(root).Execute(t.Context(), map[string]any{"edits": []any{map[string]any{"file_path": ".vscode/settings.json", "old_string": "", "new_string": "fixture"}}})
	if err == nil || !strings.Contains(err.Error(), "protected") {
		t.Fatalf("edit = %v", err)
	}
}
