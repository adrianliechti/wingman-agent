package fs

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/adrianliechti/wingman-agent/pkg/vfs"
)

func TestReplaceFilesIsOneTransaction(t *testing.T) {
	dir := t.TempDir()
	root, err := vfs.OpenRoot(vfs.Host, dir)
	if err != nil {
		t.Fatal(err)
	}
	defer root.Close()
	put := func(name, content string) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(dir, name), []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	get := func(name string) string {
		data, err := os.ReadFile(filepath.Join(dir, name))
		if err != nil {
			return "<missing>"
		}
		return string(data)
	}
	put("a.txt", "a")
	put("b.txt", "b")
	put("bin", "\x00")
	files := []Replacement{
		{Path: "a.txt", Before: []byte("a"), BeforeExists: true, BeforeMode: 0o644, After: []byte("A"), AfterExists: true, AfterMode: 0o644},
		{Path: "b.txt", Before: []byte("old"), BeforeExists: true, BeforeMode: 0o644},
		{Path: "new/c.txt", After: []byte("c"), AfterExists: true, AfterMode: 0o644},
		{Path: "bin", Before: []byte("\x00"), BeforeExists: true, BeforeMode: 0o644, After: []byte("\x00\x01"), AfterExists: true, AfterMode: 0o644},
	}
	if _, _, err := ReplaceFiles(t.Context(), root, files); err == nil || !strings.Contains(err.Error(), "b.txt") {
		t.Fatalf("a file that changed since must be refused: %v", err)
	}
	if get("a.txt") != "a" || get("new/c.txt") != "<missing>" {
		t.Fatal("a refused transaction must write nothing")
	}
	files[1].Before = []byte("b")
	changes, complete, err := ReplaceFiles(t.Context(), root, files)
	if err != nil {
		t.Fatal(err)
	}
	if get("a.txt") != "A" || get("b.txt") != "<missing>" || get("new/c.txt") != "c" || get("bin") != "\x00\x01" {
		t.Error("the files do not have their new contents")
	}
	if complete || len(changes) != 3 {
		t.Errorf("binary files cannot be recorded: complete=%v, %d changes", complete, len(changes))
	}
	if err := UndoFileChanges(t.Context(), root, changes); err != nil {
		t.Fatal(err)
	}
	if get("a.txt") != "a" || get("b.txt") != "b" || get("new/c.txt") != "<missing>" {
		t.Error("undo must restore the recorded files")
	}
	for _, path := range []string{"../out.txt", ".claude/settings.json"} {
		if _, _, err := ReplaceFiles(t.Context(), root, []Replacement{{Path: path, After: []byte("x"), AfterExists: true, AfterMode: 0o644}}); err == nil {
			t.Errorf("%s must be refused", path)
		}
	}
}
