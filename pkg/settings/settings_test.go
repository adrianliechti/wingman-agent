package settings

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/adrianliechti/wingman-agent/internal/testenv"
)

func TestSettingsDefaultAndUpdate(t *testing.T) {
	home := testenv.WingmanHome(t)

	initial, err := Load()
	if err != nil {
		t.Fatal(err)
	}
	if len(initial.Workspaces) != 0 {
		t.Fatalf("initial workspaces = %q, want none", initial.Workspaces)
	}
	if len(initial.UI) != 0 {
		t.Fatalf("unexpected settings: %v", initial.UI)
	}

	updated, err := Update(func(value *Settings) {
		value.PatchUI(map[string]any{"sample": true})
		value.AddWorkspace("first")
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(updated.Workspaces) != 1 || updated.Workspaces[0] != "first" {
		t.Fatalf("workspaces = %q, want first", updated.Workspaces)
	}
	loaded, err := Load()
	if err != nil {
		t.Fatal(err)
	}
	if loaded.UI["sample"] != true {
		t.Fatalf("settings = %v", loaded.UI)
	}

	path := filepath.Join(home, "config.json")
	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	// Windows has no POSIX permission bits; os.Stat always reports 0666 there.
	if runtime.GOOS != "windows" && info.Mode().Perm() != 0o600 {
		t.Fatalf("config permissions = %o, want 600", info.Mode().Perm())
	}
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(data), `"sample": true`) {
		t.Fatalf("setting was omitted from %s", data)
	}
}

func TestSettingsIgnoreRetiredPositions(t *testing.T) {
	home := testenv.WingmanHome(t)
	path := filepath.Join(home, "config.json")
	if err := os.WriteFile(path, []byte(`{"window.terminal.position":"bottom","workspaces":["first"],"window.sidebar.position":"left"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	updated, err := Update(func(value *Settings) {
		value.AddWorkspace("second")
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(updated.UI) != 0 || len(updated.Workspaces) != 2 || updated.Workspaces[1] != "first" {
		t.Fatalf("lost existing settings: %+v", updated)
	}
	data, err := os.ReadFile(path)
	if err != nil || strings.Contains(string(data), "window.terminal.position") || strings.Contains(string(data), "window.sidebar.position") {
		t.Fatalf("retired position was retained: %s, %v", data, err)
	}
}

func TestSettingsRejectsInvalidJSONWithoutOverwritingIt(t *testing.T) {
	home := testenv.WingmanHome(t)
	path := filepath.Join(home, "config.json")
	if err := os.WriteFile(path, []byte("{"), 0o600); err != nil {
		t.Fatal(err)
	}

	if _, err := Update(func(value *Settings) {
		value.AddWorkspace("first")
	}); err == nil {
		t.Fatal("invalid config was accepted")
	}
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if string(data) != "{" {
		t.Fatalf("invalid config was overwritten with %q", data)
	}
}

func TestSettingsUseWingmanHome(t *testing.T) {
	home := testenv.WingmanHome(t)
	got, err := path()
	if err != nil {
		t.Fatal(err)
	}
	want := filepath.Join(home, "config.json")
	if got != want {
		t.Fatalf("path() = %q, want %q", got, want)
	}
}
