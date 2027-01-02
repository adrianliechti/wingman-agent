//go:build unix

package fs

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/adrianliechti/wingman-agent/pkg/harness/tool"
	"github.com/adrianliechti/wingman-agent/pkg/vfs"
)

func createArgs(path, content string) map[string]any {
	return map[string]any{"edits": []any{map[string]any{"file_path": path, "old_string": "", "new_string": content}}}
}

// Absolute link targets are what Windows junctions always store; os.Root
// rejects them, so these tests exercise the resolved-containment fallback.
func TestReadThroughAbsoluteInRootSymlink(t *testing.T) {
	ws := t.TempDir()

	real := filepath.Join(ws, "real")
	if err := os.Mkdir(real, 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(real, "file.txt"), []byte("hello\n"), 0644); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(real, filepath.Join(ws, "link")); err != nil {
		t.Fatal(err)
	}

	root, err := vfs.OpenRoot(vfs.Host, ws)
	if err != nil {
		t.Fatal(err)
	}
	defer root.Close()

	read := ReadTool(root)

	result, err := read.Execute(context.Background(), map[string]any{"file_path": "link/file.txt"})
	if err != nil {
		t.Fatalf("read through in-root absolute symlink failed: %v", err)
	}
	if !strings.Contains(result.Content.Text(), "hello") {
		t.Fatalf("unexpected content: %q", result.Content.Text())
	}
}

func TestWriteAndEditThroughAbsoluteInRootSymlink(t *testing.T) {
	ws := t.TempDir()

	real := filepath.Join(ws, "real")
	if err := os.Mkdir(real, 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(real, filepath.Join(ws, "link")); err != nil {
		t.Fatal(err)
	}

	root, err := vfs.OpenRoot(vfs.Host, ws)
	if err != nil {
		t.Fatal(err)
	}
	defer root.Close()

	tools := Tools(root, nil)
	var edit tool_
	for _, tl := range tools {
		if tl.Name == "edit" {
			edit = tl.Execute
		}
	}

	if _, err := edit(context.Background(), map[string]any{
		"edits": []any{map[string]any{
			"file_path":  "link/new.txt",
			"old_string": "",
			"new_string": "alpha beta\n",
		}},
	}); err != nil {
		t.Fatalf("create through symlink failed: %v", err)
	}

	data, err := os.ReadFile(filepath.Join(real, "new.txt"))
	if err != nil || string(data) != "alpha beta\n" {
		t.Fatalf("file not written through link: %v %q", err, data)
	}

	if _, err := edit(context.Background(), map[string]any{
		"edits": []any{map[string]any{
			"file_path":  "link/new.txt",
			"old_string": "beta",
			"new_string": "gamma",
		}},
	}); err != nil {
		t.Fatalf("edit through symlink failed: %v", err)
	}

	data, _ = os.ReadFile(filepath.Join(real, "new.txt"))
	if string(data) != "alpha gamma\n" {
		t.Fatalf("edit did not land: %q", data)
	}
}

type tool_ = func(context.Context, map[string]any) (tool.Result, error)

// A link out of the workspace is read like the outside path it names; confined reads and every edit refuse it.
func TestEscapingSymlinkIsFollowedOnlyByUnconfinedReads(t *testing.T) {
	ws := t.TempDir()
	outside := t.TempDir()
	secret := filepath.Join(outside, "secret.txt")

	if err := os.WriteFile(secret, []byte("secret"), 0644); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, filepath.Join(ws, "leak")); err != nil {
		t.Fatal(err)
	}

	root, err := vfs.OpenRoot(vfs.Host, ws)
	if err != nil {
		t.Fatal(err)
	}
	defer root.Close()

	args := map[string]any{"file_path": "leak/secret.txt"}
	result, err := ReadTool(root).Execute(context.Background(), args)
	if err != nil || !strings.Contains(result.Content.Text(), "secret") {
		t.Fatalf("unconfined read through an escaping symlink = %q, %v", result.Content.Text(), err)
	}
	if _, err := ReadTool(root, ws).Execute(context.Background(), args); err == nil {
		t.Fatal("confined read followed an escaping symlink")
	}
	for _, edit := range []map[string]any{
		{"file_path": "leak/secret.txt", "old_string": "secret", "new_string": "changed"},
		createArgs("leak/new.txt", "escaped"),
	} {
		if _, err := EditTool(root).Execute(context.Background(), edit); err == nil {
			t.Fatal("edit followed an escaping symlink")
		}
	}
	if data, err := os.ReadFile(secret); err != nil || string(data) != "secret" {
		t.Fatalf("outside file changed: %v %q", err, data)
	}
	if _, err := os.Stat(filepath.Join(outside, "new.txt")); !os.IsNotExist(err) {
		t.Fatalf("escaping create made an outside file: %v", err)
	}
}

func TestAllowedRootFileToolsRejectEscapingSymlink(t *testing.T) {
	ws := t.TempDir()
	allowed := t.TempDir()
	outside := t.TempDir()
	secret := filepath.Join(outside, "secret.txt")
	if err := os.WriteFile(secret, []byte("secret"), 0644); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, filepath.Join(allowed, "leak")); err != nil {
		t.Fatal(err)
	}

	root, err := vfs.OpenRoot(vfs.Host, ws)
	if err != nil {
		t.Fatal(err)
	}
	defer root.Close()

	if _, err := ReadTool(root, allowed).Execute(context.Background(), map[string]any{
		"file_path": filepath.Join(allowed, "leak", "secret.txt"),
	}); err == nil {
		t.Fatal("allowed-root read followed an escaping symlink")
	}
	if _, err := EditTool(root, allowed).Execute(context.Background(), createArgs(filepath.Join(allowed, "leak", "new.txt"), "escaped")); err == nil {
		t.Fatal("allowed-root create followed an escaping symlink")
	}
	if _, err := EditTool(root, allowed).Execute(context.Background(), map[string]any{
		"file_path":  filepath.Join(allowed, "leak", "secret.txt"),
		"old_string": "secret",
		"new_string": "changed",
	}); err == nil {
		t.Fatal("allowed-root edit followed an escaping symlink")
	}

	data, err := os.ReadFile(secret)
	if err != nil || string(data) != "secret" {
		t.Fatalf("outside file changed: %v %q", err, data)
	}
	if _, err := os.Stat(filepath.Join(outside, "new.txt")); !os.IsNotExist(err) {
		t.Fatalf("escaping create made an outside file: %v", err)
	}
}

func TestAllowedRootFileToolsAcceptAbsoluteInRootSymlink(t *testing.T) {
	ws := t.TempDir()
	allowed := t.TempDir()
	real := filepath.Join(allowed, "real")
	if err := os.Mkdir(real, 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(real, "file.txt"), []byte("alpha beta\n"), 0644); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(real, filepath.Join(allowed, "link")); err != nil {
		t.Fatal(err)
	}

	root, err := vfs.OpenRoot(vfs.Host, ws)
	if err != nil {
		t.Fatal(err)
	}
	defer root.Close()
	linkedFile := filepath.Join(allowed, "link", "file.txt")

	result, err := ReadTool(root, allowed).Execute(context.Background(), map[string]any{"file_path": linkedFile})
	if err != nil || !strings.Contains(result.Content.Text(), "alpha beta") {
		t.Fatalf("read through allowed in-root symlink: %v %q", err, result.Content.Text())
	}
	if _, err := EditTool(root, allowed).Execute(context.Background(), map[string]any{
		"file_path": linkedFile, "old_string": "beta", "new_string": "gamma",
	}); err != nil {
		t.Fatalf("edit through allowed in-root symlink: %v", err)
	}
	if _, err := EditTool(root, allowed).Execute(context.Background(), createArgs(filepath.Join(allowed, "link", "new.txt"), "new")); err != nil {
		t.Fatalf("create through allowed in-root symlink: %v", err)
	}

	data, err := os.ReadFile(filepath.Join(real, "file.txt"))
	if err != nil || string(data) != "alpha gamma\n" {
		t.Fatalf("edit did not reach in-root target: %v %q", err, data)
	}
	data, err = os.ReadFile(filepath.Join(real, "new.txt"))
	if err != nil || string(data) != "new" {
		t.Fatalf("create did not reach in-root target: %v %q", err, data)
	}
}

func TestReadAcceptsAliasSpellingOfWorkspacePath(t *testing.T) {
	parent := t.TempDir()

	real := filepath.Join(parent, "real")
	if err := os.Mkdir(real, 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(real, "file.txt"), []byte("aliased"), 0644); err != nil {
		t.Fatal(err)
	}

	alias := filepath.Join(parent, "alias")
	if err := os.Symlink(real, alias); err != nil {
		t.Fatal(err)
	}

	root, err := vfs.OpenRoot(vfs.Host, real)
	if err != nil {
		t.Fatal(err)
	}
	defer root.Close()

	read := ReadTool(root)

	result, err := read.Execute(context.Background(), map[string]any{
		"file_path": filepath.Join(alias, "file.txt"),
	})
	if err != nil {
		t.Fatalf("alias spelling of a workspace path rejected: %v", err)
	}
	if !strings.Contains(result.Content.Text(), "aliased") {
		t.Fatalf("unexpected content: %q", result.Content.Text())
	}
}

func TestGrepThroughAbsoluteInRootSymlink(t *testing.T) {
	ws := t.TempDir()

	real := filepath.Join(ws, "real")
	if err := os.Mkdir(real, 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(real, "code.go"), []byte("package needlepkg\n"), 0644); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(real, filepath.Join(ws, "link")); err != nil {
		t.Fatal(err)
	}

	root, err := vfs.OpenRoot(vfs.Host, ws)
	if err != nil {
		t.Fatal(err)
	}
	defer root.Close()

	grep := GrepTool(root)

	result, err := grep.Execute(context.Background(), map[string]any{
		"pattern":     "needlepkg",
		"path":        "link",
		"output_mode": "content",
	})
	if err != nil {
		t.Fatalf("grep through symlinked path failed: %v", err)
	}
	if !strings.Contains(result.Content.Text(), "needlepkg") || !strings.Contains(result.Content.Text(), "link") {
		t.Fatalf("unexpected grep output: %q", result.Content.Text())
	}
}
