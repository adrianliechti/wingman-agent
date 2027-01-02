// Package plugin implements Agent Plugins v1.0.0. It loads plugin directories
// and exposes their skills, MCP servers, language servers, and namespaced
// lifecycle hooks.
//
// https://agent-plugins.org
package plugin

import (
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"path/filepath"
	"slices"

	"github.com/adrianliechti/wingman-agent/pkg/harness/hook/external"
	"github.com/adrianliechti/wingman-agent/pkg/layout"
	"github.com/adrianliechti/wingman-agent/pkg/lsp"
	"github.com/adrianliechti/wingman-agent/pkg/mcp"
	"github.com/adrianliechti/wingman-agent/pkg/skill"
	"github.com/adrianliechti/wingman-agent/pkg/vfs"
)

// Plugin is one loaded plugin package.
type Plugin struct {
	Name string

	Root string
	Data string

	// Personal is set for a plugin found in the user's own plugin directory.
	Personal bool

	Manifest Manifest

	Skills          []skill.Skill
	Servers         map[string]mcp.ServerConfig
	LanguageServers []lsp.Server
	Hooks           *external.Config
}

// Diagnostic reports something a plugin got wrong that did not stop the rest of
// it from loading.
type Diagnostic struct {
	Path    string
	Message string
}

func (d Diagnostic) String() string {
	return d.Path + ": " + d.Message
}

// Discover loads every plugin reachable from the project and the user's home
// directory. A plugin name resolves once: the first directory that provides it
// wins and later copies are reported. Plugins whose manifest is invalid are
// reported and skipped.
//
// projectData and personalData are the roots under which each scope's
// PLUGIN_DATA directories are created; the caller owns their location so plugin
// state sits alongside the rest of a project's state.
func Discover(workDir, projectData, personalData string) ([]Plugin, []Diagnostic) {
	return DiscoverIn(vfs.Host, workDir, projectData, personalData)
}

type loader struct {
	fsys vfs.System
}

// DiscoverIn resolves plugin manifests, paths and contributions on fsys.
func DiscoverIn(fsys vfs.System, workDir, projectData, personalData string) ([]Plugin, []Diagnostic) {
	l := loader{fsys}
	var plugins []Plugin
	var diagnostics []Diagnostic

	seen := make(map[string]string)

	for _, root := range layout.ProjectRoots(workDir, "plugins") {
		plugins, diagnostics = l.discover(root, projectData, false, plugins, diagnostics, seen)
	}

	for _, root := range layout.PersonalRootsIn(fsys, "plugins") {
		plugins, diagnostics = l.discover(root, personalData, true, plugins, diagnostics, seen)
	}

	return plugins, diagnostics
}

func (l loader) discover(root, dataRoot string, personal bool, plugins []Plugin, diagnostics []Diagnostic, seen map[string]string) ([]Plugin, []Diagnostic) {
	entries, err := vfs.ReadDir(l.fsys, root)

	if err != nil {
		return plugins, diagnostics
	}

	names := make([]string, 0, len(entries))
	for _, entry := range entries {
		if info, err := l.fsys.Stat(filepath.Join(root, entry.Name())); err == nil && info.IsDir() {
			names = append(names, entry.Name())
		}
	}
	slices.Sort(names)

	for _, name := range names {
		dir := filepath.Join(root, name)

		var p *Plugin
		var notes []string
		var err error
		if l.hasPluginManifest(dir) {
			p, notes, err = l.loadPlugin(dir, dataRoot)
		} else {
			p, notes = l.loadClaudePlugin(dir, dataRoot)
		}

		for _, note := range notes {
			diagnostics = append(diagnostics, Diagnostic{Path: dir, Message: note})
		}

		if err != nil {
			diagnostics = append(diagnostics, Diagnostic{Path: dir, Message: err.Error()})
			continue
		}
		if p == nil {
			continue
		}

		if winner, ok := seen[p.Name]; ok {
			diagnostics = append(diagnostics, Diagnostic{
				Path:    dir,
				Message: fmt.Sprintf("plugin %q is shadowed by %s", p.Name, winner),
			})
			continue
		}
		seen[p.Name] = dir
		p.Personal = personal

		plugins = append(plugins, *p)
	}

	return plugins, diagnostics
}

// Load reads one plugin directory. It returns an error only when the manifest
// is unusable; a component that fails to load is reported and skipped so the
// remaining components still work.
func Load(dir, dataRoot string) (*Plugin, []string, error) {
	return loader{vfs.Host}.loadPlugin(dir, dataRoot)
}

func (l loader) loadPlugin(dir, dataRoot string) (*Plugin, []string, error) {
	root, err := l.resolvePath(dir)
	if err != nil {
		return nil, nil, err
	}

	resolved, notes, err := l.loadResolvedManifest(root)
	if err != nil {
		return nil, notes, err
	}
	manifest := resolved.Manifest

	p := &Plugin{
		Name:     manifest.Name,
		Root:     root,
		Manifest: manifest,
	}

	if p.Data, err = l.dataDirectory(dataRoot, manifest.Name); err != nil {
		return nil, notes, err
	}

	skills, skillNotes := l.loadSkills(root, manifest.Name)
	p.Skills = skills
	notes = append(notes, skillNotes...)

	servers, serverNotes := l.loadServers(p)
	p.Servers = servers
	notes = append(notes, serverNotes...)

	languageServers, languageNotes := l.loadLanguageServers(p, resolved.LanguageServers)
	p.LanguageServers = languageServers
	notes = append(notes, languageNotes...)

	hooks, hookNotes := l.loadHooks(root, resolved)
	p.Hooks = hooks
	notes = append(notes, hookNotes...)
	if hooks.RuleCount() > 0 && p.Data != "" {
		if err := vfs.MkdirAll(l.fsys, p.Data, 0755); err != nil {
			notes = append(notes, fmt.Sprintf("disabling hooks: create data directory: %v", err))
			p.Hooks = &external.Config{}
		}
	}

	return p, notes, nil
}

func (l loader) dataDirectory(dataRoot, name string) (string, error) {
	if dataRoot == "" {
		return "", nil
	}
	resolvedDataRoot, err := l.resolvePath(dataRoot)
	if err != nil {
		return "", fmt.Errorf("resolve plugin data root: %w", err)
	}
	data, err := l.resolvePath(filepath.Join(resolvedDataRoot, name))
	if err != nil {
		return "", fmt.Errorf("resolve plugin data directory: %w", err)
	}
	if !contains(resolvedDataRoot, data) {
		return "", fmt.Errorf("plugin name %q escapes the plugin data root", name)
	}
	return data, nil
}

func (l loader) loadSkills(root, name string) ([]skill.Skill, []string) {
	var notes []string
	var skills []skill.Skill
	dir, err := l.resolveManifestPath(root, "skills", "./skills")
	if err != nil {
		return nil, []string{"skipping skills: " + err.Error()}
	}
	info, err := l.fsys.Stat(dir)
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return nil, nil
		}
		return nil, []string{"skipping skills: " + err.Error()}
	}
	if !info.IsDir() {
		return nil, []string{"skills is not a directory"}
	}
	entries, err := vfs.ReadDir(l.fsys, dir)
	if err != nil {
		return nil, []string{"skipping skills: " + err.Error()}
	}
	for _, entry := range entries {
		skillDir := filepath.Join(dir, entry.Name())
		dirInfo, statErr := l.fsys.Stat(skillDir)
		if statErr != nil || !dirInfo.IsDir() {
			continue
		}

		skillFile := filepath.Join(skillDir, "SKILL.md")
		fileInfo, statErr := l.fsys.Stat(skillFile)
		if errors.Is(statErr, fs.ErrNotExist) {
			continue
		}
		if statErr != nil || !fileInfo.Mode().IsRegular() {
			notes = append(notes, fmt.Sprintf("skipping skill %q: SKILL.md is not a regular file", entry.Name()))
			continue
		}
		resolvedFile, resolveErr := l.resolvePath(skillFile)
		if resolveErr != nil || !contains(root, resolvedFile) {
			notes = append(notes, fmt.Sprintf("skipping skill %q: SKILL.md resolves outside the plugin root", entry.Name()))
			continue
		}

		sk, loadErr := skill.Loader{System: l.fsys}.LoadFile(skillFile)
		if loadErr != nil {
			notes = append(notes, fmt.Sprintf("skipping skill %q: %v", entry.Name(), loadErr))
			continue
		}
		if msg := skill.DirectoryMismatchWarning(sk.Name, entry.Name()); msg != "" {
			notes = append(notes, msg)
		}
		if !sk.Portable() {
			notes = append(notes, fmt.Sprintf("skipping skill %q: plugin skills must use portable Agent Skills frontmatter", entry.Name()))
			continue
		}
		resolvedDir, resolveErr := l.resolvePath(skillDir)
		if resolveErr != nil || !contains(root, resolvedDir) {
			notes = append(notes, fmt.Sprintf("skipping skill %q: resolves outside the plugin root", sk.Name))
			continue
		}
		sk.Location = resolvedDir
		sk.Plugin = name
		skills = append(skills, sk)
	}

	return skills, notes
}

func (l loader) loadServers(p *Plugin) (map[string]mcp.ServerConfig, []string) {
	path := filepath.Join(p.Root, "mcp.json")

	_, err := l.fsys.Lstat(path)
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return nil, nil
		}
		return nil, []string{fmt.Sprintf("disabling MCP: inspect mcp.json: %v", err)}
	}
	resolved, err := l.resolvePath(path)
	if err != nil || !contains(p.Root, resolved) {
		return nil, []string{"mcp.json resolves outside the plugin root"}
	}
	info, err := l.fsys.Stat(resolved)
	if err != nil || !info.Mode().IsRegular() {
		return nil, []string{"mcp.json is not a regular file"}
	}

	content, err := vfs.ReadFile(l.fsys, resolved)
	if err != nil {
		return nil, []string{fmt.Sprintf("disabling MCP: %v", err)}
	}

	servers, notes, err := l.parseMCP(content, p.Manifest.Schema, p.Root, p.Data)
	if err != nil {
		return nil, append(notes, "disabling MCP: "+err.Error())
	}

	if needsData(servers) {
		if err := vfs.MkdirAll(l.fsys, p.Data, 0755); err != nil {
			return nil, append(notes, fmt.Sprintf("disabling MCP: create data directory: %v", err))
		}
	}

	return servers, notes
}

func needsData(servers map[string]mcp.ServerConfig) bool {
	for _, server := range servers {
		if server.Command != "" {
			return true
		}
	}

	return false
}

// Skills returns every plugin's skills in discovery order.
func Skills(plugins []Plugin) []skill.Skill {
	var skills []skill.Skill

	for _, p := range plugins {
		skills = append(skills, p.Skills...)
	}

	return skills
}

// Servers returns every plugin's MCP servers keyed by their declared name.
// Earlier plugins win a contested name, matching skill precedence.
func Servers(plugins []Plugin) (map[string]mcp.ServerConfig, []Diagnostic) {
	servers := make(map[string]mcp.ServerConfig)
	owners := make(map[string]string)

	var diagnostics []Diagnostic

	for _, p := range plugins {
		for _, name := range slices.Sorted(maps.Keys(p.Servers)) {
			if owner, ok := owners[name]; ok {
				diagnostics = append(diagnostics, Diagnostic{
					Path:    p.Root,
					Message: fmt.Sprintf("MCP server %q is shadowed by plugin %q", name, owner),
				})
				continue
			}

			owners[name] = p.Name
			servers[name] = p.Servers[name]
		}
	}

	return servers, diagnostics
}
