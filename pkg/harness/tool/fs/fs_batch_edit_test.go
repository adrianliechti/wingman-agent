package fs

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/adrianliechti/wingman-agent/pkg/vfs"
)

type wrappedStatSystem struct{ vfs.System }

func (r wrappedStatSystem) Stat(name string) (fs.FileInfo, error) {
	info, err := r.System.Stat(name)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, fmt.Errorf("stat in virtual project: %w", fs.ErrNotExist)
	}
	return info, err
}

func TestEditAndFreshnessAcceptWrappedMissingFile(t *testing.T) {
	files := vfs.NewMemory()
	dir := filepath.FromSlash("/work")
	if err := files.Mkdir(dir, 0755); err != nil {
		t.Fatal(err)
	}
	root, err := vfs.OpenRoot(wrappedStatSystem{files}, dir)
	if err != nil {
		t.Fatal(err)
	}
	defer root.Close()
	fresh := NewFreshness(root)
	_, err = batchEditTool(root, fresh).Execute(t.Context(), map[string]any{
		"edits": []any{map[string]any{"file_path": "new.txt", "old_string": "", "new_string": "content"}},
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := root.Remove("new.txt"); err != nil {
		t.Fatal(err)
	}
	if changes := fresh.Changed(); len(changes) != 1 || changes[0] != filepath.Join(dir, "new.txt")+" (deleted)" {
		t.Fatalf("expected deletion, got %v", changes)
	}
}

func TestCancelledBatchEditDoesNotWriteAfterWaitingForTransaction(t *testing.T) {
	root, err := vfs.OpenRoot(vfs.Host, t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer root.Close()
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	fileEditMu.Lock()
	done := make(chan error, 1)
	go func() {
		_, err := batchEditTool(root, nil).Execute(ctx, map[string]any{
			"edits": []any{map[string]any{"file_path": "cancelled.txt", "old_string": "", "new_string": "must not be written"}},
		})
		done <- err
	}()
	cancel()
	fileEditMu.Unlock()
	if err := <-done; !errors.Is(err, context.Canceled) {
		t.Errorf("cancelled edit returned %v", err)
	}
	if entries, err := os.ReadDir(root.Name()); err != nil || len(entries) != 0 {
		t.Fatalf("cancelled transaction left files: %v, %v", entries, err)
	}
}

func TestBatchEditToolSchemaIsProviderNeutral(t *testing.T) {
	directory := t.TempDir()
	root, err := vfs.OpenRoot(vfs.Host, directory)
	if err != nil {
		t.Fatal(err)
	}
	defer root.Close()

	edit := batchEditTool(root, nil)
	if edit.Execute == nil {
		t.Fatal("edit must use standard structured tool calling")
	}
	properties, ok := edit.Parameters["properties"].(map[string]any)
	if !ok || len(properties) != 1 || properties["edits"] == nil {
		t.Fatalf("schema properties = %#v, want only edits", properties)
	}
}

func TestBatchEditToolAppliesCrossFileTransaction(t *testing.T) {
	directory := t.TempDir()
	root, err := vfs.OpenRoot(vfs.Host, directory)
	if err != nil {
		t.Fatal(err)
	}
	defer root.Close()
	if err := os.WriteFile(filepath.Join(directory, "existing.txt"), []byte("one two\n"), 0o640); err != nil {
		t.Fatal(err)
	}
	// Windows only represents the read-only attribute, so compare against the
	// mode the platform actually reports.
	original, err := os.Stat(filepath.Join(directory, "existing.txt"))
	if err != nil {
		t.Fatal(err)
	}

	result, err := batchEditTool(root, nil).Execute(context.Background(), map[string]any{"edits": []any{
		map[string]any{"file_path": "existing.txt", "old_string": "one", "new_string": "ONE"},
		map[string]any{"file_path": "existing.txt", "old_string": "two", "new_string": "TWO"},
		map[string]any{"file_path": "nested/created.txt", "old_string": "", "new_string": "created\n"},
	}})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(result.Content.Text(), "3 edits across 2 files") {
		t.Fatalf("unexpected result: %q", result.Content.Text())
	}
	if contents, _ := os.ReadFile(filepath.Join(directory, "existing.txt")); string(contents) != "ONE TWO\n" {
		t.Fatalf("existing contents = %q", contents)
	}
	if contents, _ := os.ReadFile(filepath.Join(directory, "nested", "created.txt")); string(contents) != "created\n" {
		t.Fatalf("created contents = %q", contents)
	}
	if info, err := os.Stat(filepath.Join(directory, "existing.txt")); err != nil || info.Mode().Perm() != original.Mode().Perm() {
		t.Fatalf("existing mode = %v, %v", info, err)
	}
}

func TestBatchEditToolDoesNotPartiallyCommit(t *testing.T) {
	directory := t.TempDir()
	root, err := vfs.OpenRoot(vfs.Host, directory)
	if err != nil {
		t.Fatal(err)
	}
	defer root.Close()
	path := filepath.Join(directory, "existing.txt")
	if err := os.WriteFile(path, []byte("unchanged\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	_, err = batchEditTool(root, nil).Execute(context.Background(), map[string]any{"edits": []any{
		map[string]any{"file_path": "created.txt", "old_string": "", "new_string": "must not exist\n"},
		map[string]any{"file_path": "existing.txt", "old_string": "missing", "new_string": "replacement"},
	}})
	if err == nil || !strings.Contains(err.Error(), "no files changed") {
		t.Fatalf("expected atomic validation error, got %v", err)
	}
	if _, statErr := os.Stat(filepath.Join(directory, "created.txt")); !os.IsNotExist(statErr) {
		t.Fatalf("created file exists after failed transaction: %v", statErr)
	}
	if contents, _ := os.ReadFile(path); string(contents) != "unchanged\n" {
		t.Fatalf("existing contents changed to %q", contents)
	}
}

func TestBatchEditToolCreatesEmptyFile(t *testing.T) {
	directory := t.TempDir()
	root, err := vfs.OpenRoot(vfs.Host, directory)
	if err != nil {
		t.Fatal(err)
	}
	defer root.Close()

	_, err = batchEditTool(root, nil).Execute(context.Background(), map[string]any{"edits": []any{
		map[string]any{"file_path": "empty.txt", "old_string": "", "new_string": ""},
	}})
	if err != nil {
		t.Fatal(err)
	}
	info, err := os.Stat(filepath.Join(directory, "empty.txt"))
	if err != nil || info.Size() != 0 {
		t.Fatalf("empty file = %v, %v", info, err)
	}
}

func TestBatchEditToolCanCommitAcrossAllowedRoot(t *testing.T) {
	workspace := t.TempDir()
	allowed := t.TempDir()
	root, err := vfs.OpenRoot(vfs.Host, workspace)
	if err != nil {
		t.Fatal(err)
	}
	defer root.Close()
	if err := os.WriteFile(filepath.Join(workspace, "workspace.txt"), []byte("old workspace\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(allowed, "memory.txt"), []byte("old memory\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	_, err = batchEditTool(root, nil, allowed).Execute(context.Background(), map[string]any{"edits": []any{
		map[string]any{"file_path": "workspace.txt", "old_string": "old", "new_string": "new"},
		map[string]any{"file_path": filepath.Join(allowed, "memory.txt"), "old_string": "old", "new_string": "new"},
	}})
	if err != nil {
		t.Fatal(err)
	}
	for _, path := range []string{filepath.Join(workspace, "workspace.txt"), filepath.Join(allowed, "memory.txt")} {
		contents, err := os.ReadFile(path)
		if err != nil || !strings.HasPrefix(string(contents), "new") {
			t.Fatalf("%s = %q, %v", path, contents, err)
		}
	}
}

func TestBatchEditToolRejectsOutsidePathBeforeWriting(t *testing.T) {
	workspace := t.TempDir()
	outside := t.TempDir()
	root, err := vfs.OpenRoot(vfs.Host, workspace)
	if err != nil {
		t.Fatal(err)
	}
	defer root.Close()

	_, err = batchEditTool(root, nil).Execute(context.Background(), map[string]any{"edits": []any{
		map[string]any{"file_path": "created.txt", "old_string": "", "new_string": "must not exist"},
		map[string]any{"file_path": filepath.Join(outside, "escape.txt"), "old_string": "", "new_string": "escape"},
	}})
	// Inkling 2 Small took the workspace entry of such a batch as applied until the refusal said otherwise.
	if err == nil || !strings.Contains(err.Error(), "outside workspace") || !strings.HasSuffix(err.Error(), "(no files changed)") {
		t.Fatalf("expected an outside-workspace error that reports no files changed, got %v", err)
	}
	if _, statErr := os.Stat(filepath.Join(workspace, "created.txt")); !os.IsNotExist(statErr) {
		t.Fatalf("created file exists after rejected batch: %v", statErr)
	}
}

func TestBatchEditToolReportsAllFailedEntriesInOneTurn(t *testing.T) {
	directory := t.TempDir()
	root, err := vfs.OpenRoot(vfs.Host, directory)
	if err != nil {
		t.Fatal(err)
	}
	defer root.Close()
	if err := os.WriteFile(filepath.Join(directory, "a.txt"), []byte("alpha\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(directory, "b.txt"), []byte("beta\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	_, err = batchEditTool(root, nil).Execute(context.Background(), map[string]any{"edits": []any{
		map[string]any{"file_path": "a.txt", "old_string": "missing_a", "new_string": "x"},
		map[string]any{"file_path": "b.txt", "old_string": "missing_b", "new_string": "y"},
	}})
	if err == nil {
		t.Fatal("expected error")
	}
	if strings.Count(err.Error(), "(no files changed)") != 1 || !strings.HasSuffix(err.Error(), "(no files changed)") {
		t.Fatalf("expected one outcome for the whole batch: %v", err)
	}
	for _, want := range []string{"edits[0] for a.txt", "edits[1] for b.txt"} {
		if !strings.Contains(err.Error(), want) {
			t.Fatalf("error %q missing %q", err, want)
		}
	}
}
