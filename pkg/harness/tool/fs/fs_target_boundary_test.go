package fs

import (
	"os"
	"path/filepath"
	"runtime"
	"testing"

	"github.com/adrianliechti/wingman-agent/internal/sandboxpolicy"
	"github.com/adrianliechti/wingman-agent/internal/testenv"
	"github.com/adrianliechti/wingman-agent/pkg/vfs"
)

func TestFileTargetRejectsReplacedAllowedRoot(t *testing.T) {
	for _, kind := range []string{"symlink", "junction"} {
		t.Run(kind, func(t *testing.T) {
			base := t.TempDir()
			workspace := filepath.Join(base, "workspace")
			allowed, outside := filepath.Join(base, "allowed"), filepath.Join(base, "outside")
			for _, dir := range []string{workspace, allowed, outside} {
				if err := os.Mkdir(dir, 0755); err != nil {
					t.Fatal(err)
				}
			}
			for dir, content := range map[string]string{allowed: "allowed", outside: "secret"} {
				if err := os.WriteFile(filepath.Join(dir, "note.txt"), []byte(content), 0644); err != nil {
					t.Fatal(err)
				}
			}
			root, err := vfs.OpenRoot(vfs.Host, workspace)
			if err != nil {
				t.Fatal(err)
			}
			defer root.Close()
			target, err := resolveFileTarget(vfs.Host, filepath.Join(allowed, "note.txt"), workspace, []string{allowed}, "read file")
			if err != nil {
				t.Fatal(err)
			}
			search, err := resolveSearchTarget(allowed, workspace, root, []string{allowed}, "search")
			if err != nil {
				t.Fatal(err)
			}
			defer search.Close()
			// Windows refuses to rename a directory while a handle to it is
			// open, so the search handle itself pins the allowed root there.
			// Release it to exercise the per-operation targets.
			pinned := runtime.GOOS == "windows"
			if pinned {
				if err := os.Rename(allowed, filepath.Join(base, "moved")); err == nil {
					t.Fatal("renamed an allowed root held open by a search")
				}
				search.Close()
			}
			// Replace the authorized directory between target resolution and I/O.
			if err := os.Rename(allowed, filepath.Join(base, "moved")); err != nil {
				t.Fatal(err)
			}
			testenv.DirLink(t, kind, outside, allowed)
			if _, err := statFileTarget(root, target); err == nil {
				t.Error("stat followed a replacement allowed root")
			}
			if data, err := readFileTarget(root, target); err == nil {
				t.Errorf("read followed a replacement allowed root: %q", data)
			}
			if file, err := openFileTarget(root, target); err == nil {
				file.Close()
				t.Error("streaming read followed a replacement allowed root")
			}
			if _, _, closeRoot, err := transactionLocation(root, target, true); err == nil {
				if closeRoot != nil {
					closeRoot()
				}
				t.Error("edit transaction followed a replacement allowed root")
			}
			if data, err := os.ReadFile(filepath.Join(outside, "note.txt")); err != nil || string(data) != "secret" {
				t.Errorf("outside file was changed: %q, %v", data, err)
			}
			// Searches retain their original handle for the whole request.
			if pinned {
				return
			}
			data, err := search.Root.ReadFile("note.txt")
			if runtime.GOOS == "js" || runtime.GOOS == "plan9" {
				// These platforms only have a path. A moved directory must
				// invalidate the search before it reads the replacement.
				if err == nil || data != nil {
					t.Errorf("search followed a replaced directory: %q, %v", data, err)
				}
				return
			}
			if err != nil || string(data) != "allowed" {
				t.Errorf("search lost its original allowed root: %q, %v", data, err)
			}
		})
	}
}

func TestEditTransactionRefusesTargetAdmittedOnlyForReading(t *testing.T) {
	workspace, outside := t.TempDir(), t.TempDir()
	root, err := vfs.OpenRoot(vfs.Host, workspace)
	if err != nil {
		t.Fatal(err)
	}
	defer root.Close()
	target, err := resolveReadTarget(vfs.Host, filepath.Join(outside, "note.txt"), workspace, nil, nil, "read file", sandboxpolicy.NewCredentialGuard(workspace))
	if err != nil || target.InWorkspace || target.RootPath != "" {
		t.Fatalf("unconfined read target = %+v, %v", target, err)
	}
	if _, _, closeRoot, err := transactionLocation(root, target, true); err == nil {
		if closeRoot != nil {
			closeRoot()
		}
		t.Fatal("an edit transaction accepted a target admitted only for reading")
	}
}
