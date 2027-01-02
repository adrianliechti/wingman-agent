package code

import (
	"crypto/sha256"
	"errors"
	"fmt"
	"io/fs"
	"path/filepath"
	"strings"

	"github.com/adrianliechti/wingman-agent/pkg/layout"
	"github.com/adrianliechti/wingman-agent/pkg/vfs"
)

// SessionStorageRoot is the directory used to locate builtin session journals.
// Linked worktrees and subdirectories share their repository's journals.
func SessionStorageRoot(workingDir string) string {
	return sessionStorageRoot(vfs.Host, workingDir)
}

func sessionStorageRoot(fsys vfs.System, workingDir string) string {
	if root := findCanonicalGitRoot(fsys, workingDir); root != "" {
		return root
	}
	return workingDir
}

func projectKey(fsys vfs.System, workingDir string) string {
	root := sessionStorageRoot(fsys, workingDir)
	if absolute, err := vfs.Abs(fsys, root); err == nil {
		root = absolute
	}

	sanitized := filepath.Clean(root)
	if !vfs.IsHost(fsys) {
		// Virtual filesystems can distinguish /A, /a, /a_b and /a/b. Keep
		// the entire path, including the root, in the project identity.
		return fmt.Sprintf("%x", sha256.Sum256([]byte(filepath.ToSlash(sanitized))))
	}

	// Keep the established directory names for existing host journals.
	if vol := filepath.VolumeName(sanitized); vol != "" {
		sanitized = strings.TrimPrefix(sanitized, vol)
		// A drive root has no remaining directory name. An empty key would
		// put every drive's sessions, memory and trust in projects/ itself.
		if len(vol) == 2 && sanitized == string(filepath.Separator) {
			return "drive-" + strings.ToLower(vol[:1])
		}
	}

	sanitized = strings.TrimPrefix(sanitized, string(filepath.Separator))
	sanitized = strings.ReplaceAll(sanitized, string(filepath.Separator), "_")
	sanitized = strings.ToLower(sanitized)

	return sanitized
}

func globalMCPConfigPath(fsys vfs.System) string {
	path, _ := layout.WingmanPathIn(fsys, "mcp.json")
	return path
}

// ProjectStateDir holds the memory, sessions, trust decisions and plugin
// data of a project on the host.
func ProjectStateDir(workingDir string) string {
	return projectStateDir(vfs.Host, workingDir)
}

func projectStateDir(fsys vfs.System, workingDir string) string {
	key := projectKey(fsys, workingDir)
	path, err := layout.WingmanPathIn(fsys, "projects", key)
	if err == nil {
		return path
	}
	return filepath.Join(vfs.TempDir(fsys), ".wingman", "projects", key)
}

// StateDir stays fixed even if a session initializes or changes a repository.
func (w *Workspace) StateDir() string {
	if w.stateDir != "" {
		return w.stateDir
	}
	return projectStateDir(w.System(), w.RootPath)
}

func personalPluginDataDir(fsys vfs.System) string {
	path, _ := layout.WingmanPathIn(fsys, "plugin-data")
	return path
}

func SessionsDir(workingDir string) string {
	return SessionsDirIn(vfs.Host, workingDir)
}

// SessionsDirIn locates a project's journals without opening a workspace.
func SessionsDirIn(fsys vfs.System, workingDir string) string {
	return filepath.Join(projectStateDir(fsys, workingDir), "sessions")
}

// SessionStores lists the sessions directory of every project that has state.
func SessionStores() ([]string, error) {
	projects, err := layout.WingmanPath("projects")
	if err != nil {
		return nil, err
	}
	entries, err := vfs.ReadDir(vfs.Host, projects)
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return nil, err
	}
	var stores []string
	for _, entry := range entries {
		if entry.IsDir() {
			stores = append(stores, filepath.Join(projects, entry.Name(), "sessions"))
		}
	}
	return stores, nil
}

func findCanonicalGitRoot(fsys vfs.System, dir string) string {
	cur := filepath.Clean(dir)
	for {
		gitPath := filepath.Join(cur, ".git")
		info, err := fsys.Lstat(gitPath)
		if err == nil {
			if info.IsDir() {
				return cur
			}
			if root := resolveWorktreeRoot(fsys, cur, gitPath); root != "" {
				return root
			}
			return cur
		}
		parent := filepath.Dir(cur)
		if parent == cur {
			return ""
		}
		cur = parent
	}
}

func resolveWorktreeRoot(fsys vfs.System, worktreeDir, gitFile string) string {
	data, err := vfs.ReadFile(fsys, gitFile)
	if err != nil {
		return ""
	}

	const prefix = "gitdir:"
	line := strings.TrimSpace(string(data))
	if !strings.HasPrefix(line, prefix) {
		return ""
	}

	gitdir := strings.TrimSpace(strings.TrimPrefix(line, prefix))
	if !vfs.IsAbs(gitdir) {
		gitdir = filepath.Join(worktreeDir, gitdir)
	}
	gitdir = filepath.Clean(gitdir)

	if data, err := vfs.ReadFile(fsys, filepath.Join(gitdir, "commondir")); err == nil {
		common := strings.TrimSpace(string(data))
		if !vfs.IsAbs(common) {
			common = filepath.Join(gitdir, common)
		}
		return filepath.Dir(filepath.Clean(common))
	}

	// Submodules also live under .git (in modules/), but they are their own project.
	parent := filepath.Dir(filepath.Dir(gitdir))
	if filepath.Base(filepath.Dir(gitdir)) == "worktrees" && filepath.Base(parent) == ".git" {
		return filepath.Dir(parent)
	}
	return ""
}
