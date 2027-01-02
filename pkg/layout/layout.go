// Package layout resolves Wingman's user-data path and ordered project and
// personal configuration roots.
package layout

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/adrianliechti/wingman-agent/pkg/vfs"
)

const (
	wingmanHomeEnv = "WINGMAN_HOME"
	wingmanDir     = ".wingman"
	agentsDir      = ".agents"
	claudeDir      = ".claude"
)

// WingmanPath returns an absolute path beneath the root for Wingman-owned user
// data. WINGMAN_HOME replaces the default ~/.wingman directory as a unit.
func WingmanPath(parts ...string) (string, error) {
	return WingmanPathIn(vfs.Host, parts...)
}

// UserHomeDir keeps virtual workspaces independent of process settings.
// The default agrees with the browser shell.
func UserHomeDir(fsys vfs.System) (string, error) {
	if vfs.IsHost(fsys) {
		return os.UserHomeDir()
	}
	return filepath.FromSlash("/home/user"), nil
}

// ExpandHome expands a leading ~ using the home directory of fsys.
func ExpandHome(fsys vfs.System, path string) string {
	if path == "~" || strings.HasPrefix(path, "~/") || strings.HasPrefix(path, `~\`) {
		if home, err := UserHomeDir(fsys); err == nil && home != "" {
			if path == "~" {
				return home
			}
			return filepath.Join(home, path[2:])
		}
	}
	return path
}

// WingmanPathIn resolves application state on the specified filesystem.
func WingmanPathIn(fsys vfs.System, parts ...string) (string, error) {
	var root string
	if vfs.IsHost(fsys) {
		root = os.Getenv(wingmanHomeEnv)
	}
	if root == "" {
		home, err := UserHomeDir(fsys)
		if err != nil {
			return "", err
		}
		root = filepath.Join(home, wingmanDir)
	}

	root, err := vfs.Abs(fsys, root)
	if err != nil {
		return "", err
	}

	path := filepath.Join(append([]string{root}, parts...)...)
	relative, err := filepath.Rel(root, path)
	if err != nil {
		return "", err
	}
	if relative == ".." || strings.HasPrefix(relative, ".."+string(filepath.Separator)) {
		return "", fmt.Errorf("path escapes WINGMAN_HOME: %s", path)
	}

	return path, nil
}

// RepositoryDirs lists directories from workDir up to the nearest Git root.
// A .git file marks a worktree just like a .git directory. Outside a repository
// only the working directory contributes configuration.
func RepositoryDirs(workDir string) []string {
	return RepositoryDirsIn(vfs.Host, workDir)
}

// RepositoryDirsIn finds the configuration directories on fsys.
func RepositoryDirsIn(fsys vfs.System, workDir string) []string {
	dirs := []string{filepath.Clean(workDir)}
	for dir := dirs[0]; ; {
		if _, err := fsys.Stat(filepath.Join(dir, ".git")); err == nil {
			return dirs
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			return dirs[:1]
		}
		dirs = append(dirs, parent)
		dir = parent
	}
}

// ProjectRoots returns the per-project directories holding name, in precedence
// order.
func ProjectRoots(workDir, name string) []string {
	roots := make([]string, 0, 3)

	for _, dir := range [...]string{wingmanDir, agentsDir, claudeDir} {
		roots = append(roots, filepath.Join(workDir, dir, name))
	}

	return roots
}

// PersonalRoots returns the per-user directories holding name, in precedence
// order. WINGMAN_HOME affects the Wingman root only; compatible .agents and
// .claude roots remain relative to the operating-system home directory.
func PersonalRoots(name string) []string {
	return PersonalRootsIn(vfs.Host, name)
}

// PersonalRootsIn returns the user configuration directories on fsys.
func PersonalRootsIn(fsys vfs.System, name string) []string {
	roots := make([]string, 0, 3)

	if path, err := WingmanPathIn(fsys, name); err == nil {
		roots = append(roots, path)
	}

	home, err := UserHomeDir(fsys)
	if err != nil {
		return roots
	}

	for _, dir := range [...]string{agentsDir, claudeDir} {
		roots = append(roots, filepath.Join(home, dir, name))
	}

	return roots
}

// Roots returns the project roots followed by the personal roots, which is the
// full precedence order for name.
func Roots(workDir, name string) []string {
	return append(ProjectRoots(workDir, name), PersonalRoots(name)...)
}
