package server

import (
	"encoding/json"
	"os"
	"path/filepath"
	"runtime"
	"testing"

	"github.com/adrianliechti/wingman-agent/internal/testenv"
	"github.com/adrianliechti/wingman-agent/server/ahp"
	types "github.com/microsoft/agent-host-protocol/clients/go/ahptypes"
)

func copyResource(test *testing.T, app *Server, from, to string) error {
	test.Helper()
	h := app.Project
	raw, _ := json.Marshal(map[string]any{"channel": types.RootResourceURI, "source": h.fileURI(from), "destination": h.fileURI(to), "failIfExists": true})
	_, err := h.resource(ahp.Request{Method: "resourceCopy", Params: raw})
	return err
}

func TestFileCopyRejectsOwnDescendants(test *testing.T) {
	for _, tc := range []struct {
		name  string
		alias string
		to    string
	}{
		{name: "direct", to: "source/copy"},
		{name: "missing parent", to: "source/new/copy"},
		{name: "directory alias", alias: "source", to: "alias/copy"},
		{name: "descendant alias", alias: "source/child", to: "alias/copy"},
	} {
		test.Run(tc.name, func(test *testing.T) {
			dir := test.TempDir()
			if err := os.MkdirAll(filepath.Join(dir, "source", "child"), 0755); err != nil {
				test.Fatal(err)
			}
			if tc.alias != "" {
				testenv.DirLink(test, "symlink", filepath.FromSlash(tc.alias), filepath.Join(dir, "alias"))
			}
			app := newEditorTestServer(test, dir)
			if err := copyResource(test, app, "source", tc.to); err == nil {
				test.Error("copy into its own source was accepted")
			}
			if _, err := app.Project.workspace.Root.Lstat(filepath.ToSlash(tc.to)); !os.IsNotExist(err) {
				test.Errorf("rejected copy created its destination: %v", err)
			}
		})
	}
}

func TestFileCopyAllowsSiblingDirectory(test *testing.T) {
	dir := test.TempDir()
	if err := os.Mkdir(filepath.Join(dir, "source"), 0755); err != nil {
		test.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "source", "file.txt"), []byte("contents"), 0644); err != nil {
		test.Fatal(err)
	}
	app := newEditorTestServer(test, dir)
	if err := copyResource(test, app, "source", "source-copy"); err != nil {
		test.Fatal(err)
	}
	content, err := app.Project.workspace.Root.ReadFile("source-copy/file.txt")
	if err != nil || string(content) != "contents" {
		test.Fatalf("copy content = %q, error = %v", content, err)
	}
}

func TestFileCopyPreservesSymlinks(test *testing.T) {
	dir := test.TempDir()
	if err := os.MkdirAll(filepath.Join(dir, "source", "nested"), 0755); err != nil {
		test.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "source", "file.txt"), []byte("contents"), 0644); err != nil {
		test.Fatal(err)
	}
	links := map[string]string{"file-link": "file.txt", "directory-link": "nested", "broken-link": "missing"}
	for name, target := range links {
		testenv.DirLink(test, "symlink", target, filepath.Join(dir, "source", name))
	}
	app := newEditorTestServer(test, dir)
	for _, from := range []string{"source", "source/file-link"} {
		test.Run(from, func(test *testing.T) {
			to := from + "-copy"
			if err := copyResource(test, app, from, to); err != nil {
				test.Fatal(err)
			}
			want := links
			if from != "source" {
				want = map[string]string{".": "file.txt"}
			}
			for name, target := range want {
				got, err := app.Project.workspace.Root.ReadLink(filepath.ToSlash(filepath.Join(to, name)))
				if err != nil || got != target {
					test.Errorf("copied link %s = %q, %v; want %q", name, got, err, target)
				}
			}
		})
	}
}

func TestFileCopyKeepsReadOnlyDirectories(test *testing.T) {
	if runtime.GOOS == "windows" || os.Geteuid() == 0 {
		test.Skip("needs POSIX permissions enforced for the current user")
	}
	dir := test.TempDir()
	if err := os.MkdirAll(filepath.Join(dir, "source", "nested"), 0755); err != nil {
		test.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "source", "nested", "file.txt"), []byte("contents"), 0644); err != nil {
		test.Fatal(err)
	}
	dirs := []string{"source", "source/nested", "source-copy", "source-copy/nested"}
	test.Cleanup(func() {
		for _, name := range dirs {
			_ = os.Chmod(filepath.Join(dir, name), 0755)
		}
	})
	for _, name := range dirs[:2] {
		if err := os.Chmod(filepath.Join(dir, name), 0555); err != nil {
			test.Fatal(err)
		}
	}
	app := newEditorTestServer(test, dir)
	if err := copyResource(test, app, "source", "source-copy"); err != nil {
		test.Fatal(err)
	}
	content, err := app.Project.workspace.Root.ReadFile("source-copy/nested/file.txt")
	if err != nil || string(content) != "contents" {
		test.Fatalf("copy content = %q, error = %v", content, err)
	}
	for _, name := range dirs[2:] {
		info, err := app.Project.workspace.Root.Stat(filepath.ToSlash(name))
		if err != nil || info.Mode().Perm() != 0555 {
			test.Errorf("copied directory %s: %v, %v; want mode 0555", name, info, err)
		}
	}
}
