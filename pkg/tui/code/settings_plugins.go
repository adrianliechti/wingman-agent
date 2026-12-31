package code

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"

	"github.com/adrianliechti/wingman-agent/pkg/layout"
	"github.com/adrianliechti/wingman-agent/pkg/plugin"
)

const restartNotice = "The agent then restarts and continues this session. Its background work ends."

// showPluginSettings lists the plugins, with the cursor on one of them.
func (a *App) showPluginSettings(from pickerPath, name string) {
	title := from.join("plugins")
	var menu settingsMenu
	for _, p := range a.agent.Workspace().Plugins {
		scope := "project"
		if p.Personal {
			scope = "personal"
		}
		menu.add(PopupItem{ID: "plugin:" + p.Name, Label: p.Name, Value: scope, Detail: pluginBrings(p)}, func() {
			a.showPlugin(pickerPath{title, func() { a.showPluginSettings(from, p.Name) }}, p)
		})
	}
	menu.add(PopupItem{ID: "install", Label: "Install a plugin", Detail: "from a Git repository"}, func() { a.installPlugin(from) })
	popup := a.showSettingsMenu(title, menu, from.back)
	if name != "" {
		popup.SelectID("plugin:" + name)
	}
}

func (a *App) showPlugin(from pickerPath, p plugin.Plugin) {
	path, link := personalPluginPath(p.Root)
	item := PopupItem{ID: "remove", Label: "Remove", Detail: "deletes " + path}
	question := "Remove the plugin " + p.Name + "? This deletes " + path + "."
	switch {
	case !p.Personal:
		item.Disabled, item.DisabledReason = true, "belongs to the project"
	case path == "":
		item.Disabled, item.DisabledReason = true, "not in a personal plugin folder"
	case link:
		item.Detail = "deletes the link " + path
		question = "Remove the plugin " + p.Name + "? This deletes the link " + path + " and keeps the plugin itself."
	}
	var menu settingsMenu
	menu.add(item, func() {
		removed := false
		a.runSettingsForm(func(f *settingsForm) (string, error) {
			f.confirm(question+"\n\n"+restartNotice, "Remove it")
			if f.err != nil {
				return "", f.err
			}
			err := os.RemoveAll(path) // which does not follow a link
			removed = err == nil
			return "Removed " + p.Name, err
		}, func() { a.pluginsChanged(removed, func() { a.showPlugin(from, p) }) })
	})
	popup := a.showSettingsMenu(from.join(p.Name), menu, from.back)
	popup.header = append(pluginLines([]plugin.Plugin{p}, a.width()), "")
}

// personalPluginPath finds what to delete for a plugin, whose root is resolved.
func personalPluginPath(root string) (path string, link bool) {
	for _, dir := range layout.PersonalRoots("plugins") {
		entries, err := os.ReadDir(dir)
		if err != nil {
			continue
		}
		for _, entry := range entries {
			path := filepath.Join(dir, entry.Name())
			resolved, err := filepath.EvalSymlinks(path)
			if path != root && (err != nil || resolved != root) {
				continue
			}
			info, err := os.Lstat(path)
			return path, err == nil && info.Mode()&(os.ModeSymlink|os.ModeIrregular) != 0
		}
	}
	return "", false
}

func (a *App) pluginsChanged(changed bool, otherwise func()) {
	if changed {
		a.restartAgent()
	} else {
		otherwise()
	}
}

func (a *App) installPlugin(from pickerPath) {
	loaded := a.agent.Workspace().Plugins
	installed := false
	a.runSettingsForm(func(f *settingsForm) (string, error) {
		source := f.line(lineQuestion{prompt: "Git repository of the plugin", placeholder: "https://github.com/…"}, func(source string) error {
			if strings.HasPrefix(source, "git@") || strings.HasPrefix(source, "ssh://") || strings.HasPrefix(source, "https://") {
				return nil
			}
			return errors.New("Enter an address that starts with https://, ssh:// or git@")
		})
		if f.err != nil {
			return "", f.err
		}
		root, err := layout.WingmanPath("plugins")
		if err != nil {
			return "", err
		}
		ctx, cancel := f.pause("Fetching the plugin…")
		defer cancel()
		p, err := fetchPlugin(ctx, source, root, func(p plugin.Plugin, problems []string) error {
			if slices.ContainsFunc(loaded, func(other plugin.Plugin) bool { return other.Name == p.Name }) {
				return fmt.Errorf("a plugin named %q is already installed; remove it first", p.Name)
			}
			question := "Install the plugin " + strings.TrimSpace(p.Name+" "+p.Manifest.Version) + "?"
			if p.Manifest.Description != "" {
				question += "\n" + commandLine(p.Manifest.Description)
			}
			if brings := pluginBrings(p); brings != "" {
				question += "\n\nIt adds " + brings + "."
			}
			for _, problem := range problems {
				question += "\nProblem: " + problem
			}
			f.confirm(question+"\n\nHooks and servers run with your permissions, so only install what you trust. "+restartNotice, "Install it")
			return f.err
		})
		installed = err == nil
		return "Installed " + p.Name, err
	}, func() { a.pluginsChanged(installed, func() { a.showPluginSettings(from, "") }) })
}

// fetchPlugin clones a repository beside the plugins at root, and moves it
// there if it is a plugin that approve lets in.
func fetchPlugin(ctx context.Context, source, root string, approve func(plugin.Plugin, []string) error) (plugin.Plugin, error) {
	var none plugin.Plugin
	if err := os.MkdirAll(root, 0o755); err != nil {
		return none, err
	}
	temp, err := os.MkdirTemp(filepath.Dir(root), ".plugin-")
	if err != nil {
		return none, err
	}
	defer os.RemoveAll(temp)
	clone := filepath.Join(temp, "plugin")
	cmd := exec.CommandContext(ctx, "git", "clone", "--quiet", "--depth", "1", "--", source, clone)
	// Git and SSH must not ask in the terminal, which the UI uses.
	cmd.Env = append(os.Environ(), "GIT_TERMINAL_PROMPT=0")
	if os.Getenv("GIT_SSH_COMMAND") == "" {
		cmd.Env = append(cmd.Env, "GIT_SSH_COMMAND=ssh -oBatchMode=yes")
	}
	if out, err := cmd.CombinedOutput(); err != nil {
		return none, fmt.Errorf("git clone: %w\n%s", err, strings.TrimSpace(string(out)))
	}
	p, problems, err := plugin.Load(clone, filepath.Join(temp, "data"))
	if err != nil {
		return none, fmt.Errorf("this repository is not a plugin: %w", err)
	}
	if !filepath.IsLocal(p.Name) || strings.ContainsAny(p.Name, `/\`) || p.Name == "." {
		return none, fmt.Errorf("invalid plugin name %q", p.Name)
	}
	target := filepath.Join(root, p.Name)
	if _, err := os.Lstat(target); err == nil {
		return none, fmt.Errorf("%s already exists; remove it first", target)
	}
	if err := approve(*p, problems); err != nil {
		return none, err
	}
	return *p, os.Rename(clone, target)
}
