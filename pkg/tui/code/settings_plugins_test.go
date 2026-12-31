package code

import (
	"errors"
	"os"
	"path/filepath"
	"testing"

	"github.com/adrianliechti/wingman-agent/internal/testenv"
	"github.com/adrianliechti/wingman-agent/pkg/plugin"
)

func pluginRepository(t *testing.T) string {
	t.Helper()
	repo := testenv.GitRepo(t)
	if err := os.CopyFS(repo, os.DirFS("../../../examples/plugins/release-tools")); err != nil {
		t.Fatal(err)
	}
	testenv.Git(t, repo, "add", ".")
	testenv.Git(t, repo, "-c", "user.name=t", "-c", "user.email=t@example.com", "commit", "-qm", "one")
	return repo
}

func TestFetchPlugin(t *testing.T) {
	repo := pluginRepository(t)
	home := testenv.WingmanHome(t)
	root := filepath.Join(home, "plugins")
	yes := func(plugin.Plugin, []string) error { return nil }
	declined := errors.New("no")
	left := func() int { entries, _ := os.ReadDir(root); return len(entries) }

	if _, err := fetchPlugin(t.Context(), repo, root, func(p plugin.Plugin, _ []string) error {
		if p.Name != "release-tools" || len(p.Skills) == 0 {
			t.Errorf("asks about %+v", p)
		}
		return declined
	}); err != declined || left() != 0 {
		t.Fatalf("%v, %d installed", err, left())
	}
	if _, err := fetchPlugin(t.Context(), repo, root, yes); err != nil || left() != 1 {
		t.Fatalf("%v, %d installed", err, left())
	}
	if _, err := fetchPlugin(t.Context(), repo, root, yes); err == nil {
		t.Error("replaced a plugin")
	}
	empty := testenv.GitRepo(t)
	testenv.Git(t, empty, "-c", "user.name=t", "-c", "user.email=t@example.com", "commit", "-q", "--allow-empty", "-m", "one")
	if _, err := fetchPlugin(t.Context(), empty, root, yes); err == nil || left() != 1 {
		t.Error("installed a repository without a plugin")
	}
	if entries, _ := os.ReadDir(home); len(entries) != 1 {
		t.Errorf("left behind %v", entries)
	}
}

func TestPluginSettingsRemoveAndRestart(t *testing.T) {
	for _, kind := range []string{"directory", "symlink"} {
		t.Run(kind, func(t *testing.T) {
			a := newSettingsPagesTestApp(t)
			a.quit = make(chan struct{})
			restarted := ""
			a.WithAgents(AgentSource{Restart: func(id string) { restarted = id }})
			source, _ := filepath.EvalSymlinks(pluginRepository(t))
			root := filepath.Join(os.Getenv("WINGMAN_HOME"), "plugins")
			if err := os.MkdirAll(root, 0o755); err != nil {
				t.Fatal(err)
			}
			at := filepath.Join(root, "tools")
			if kind == "symlink" {
				testenv.DirLink(t, kind, source, at)
			} else if err := os.CopyFS(at, os.DirFS(source)); err != nil {
				t.Fatal(err)
			}
			workspace := a.agent.Workspace()
			workspace.Plugins, _ = plugin.Discover(workspace.RootPath, t.TempDir(), t.TempDir())
			if len(workspace.Plugins) != 1 {
				t.Fatalf("%+v", workspace.Plugins)
			}

			a.phase.Store(int32(PhaseThinking))
			a.runSettingsCommand("plugins")
			if a.popup != nil {
				t.Fatal("opened during a turn")
			}
			a.phase.Store(int32(PhaseIdle))
			a.runSettingsCommand("plugins")
			pick(t, a, "release-tools")
			pick(t, a, "Remove")
			pick(t, a, "Cancel")
			pick(t, a, "Remove")
			pick(t, a, "Remove it")
			until(t, a, "the restart", func() bool { return restarted != "" })
			if _, err := os.Lstat(at); !errors.Is(err, os.ErrNotExist) || restarted != a.sessionID {
				t.Errorf("%v, restarted %q", err, restarted)
			}
			if _, err := os.Stat(filepath.Join(source, "plugin.json")); err != nil {
				t.Errorf("deleted what the link points to: %v", err)
			}
		})
	}
	a := newSettingsPagesTestApp(t)
	a.showPlugin(pickerPath{}, plugin.Plugin{Name: "shared", Root: t.TempDir()})
	if item, _ := popupItem(a, "Remove"); !item.Disabled {
		t.Error("offers to remove a plugin of the project")
	}
}
