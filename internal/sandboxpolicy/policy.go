// Package sandboxpolicy defines the filesystem boundary shared by command and
// file tools. Platform sandboxes enforce it independently of model decisions.
package sandboxpolicy

import (
	"fmt"
	"path/filepath"
	"runtime"
	"slices"
	"strings"

	"github.com/adrianliechti/wingman-agent/pkg/vfs"
)

// Git metadata stays writable so commands can stage and commit. The sandbox
// prevents accidents; it does not stop a hostile command from planting hooks
// that the user's own Git runs later.
var ProtectedDirs = []string{".vscode", ".idea", ".codex", ".wingman", ".agents", ".claude"}
var ProtectedFiles = []string{".envrc"}
var ProtectedRootFiles = []string{"mcp.json", ".mcp.json", ".gitmodules", ".bashrc", ".bash_profile", ".zshrc", ".zprofile", ".profile"}

func Canonical(path string) string { return CanonicalIn(vfs.Host, path) }

// CanonicalIn is Canonical for a path of fsys.
func CanonicalIn(fsys vfs.System, path string) string {
	if resolved, err := vfs.ResolveExistingPrefix(fsys, path); err == nil {
		return filepath.Clean(resolved)
	}
	return filepath.Clean(path)
}

func ProtectedRelative(path string) bool {
	path = filepath.ToSlash(filepath.Clean(path))
	if runtime.GOOS == "windows" || runtime.GOOS == "darwin" {
		path = strings.ToLower(path)
	}
	for part := range strings.SplitSeq(path, "/") {
		if slices.Contains(ProtectedDirs, part) {
			return true
		}
		if slices.Contains(ProtectedFiles, part) {
			return true
		}
	}
	return slices.Contains(ProtectedRootFiles, path)
}

// CheckWrite checks both the requested spelling and its resolved destination.
// It also covers new descendants of an existing symlinked directory.
func CheckWrite(root, path string) error { return CheckWriteIn(vfs.Host, root, path) }

// CheckWriteIn is CheckWrite for paths of fsys.
func CheckWriteIn(fsys vfs.System, root, path string) error {
	if !vfs.IsAbs(path) {
		path = filepath.Join(root, path)
	}
	for _, pair := range [][2]string{{filepath.Clean(root), filepath.Clean(path)}, {CanonicalIn(fsys, root), CanonicalIn(fsys, path)}} {
		rel, err := filepath.Rel(pair[0], pair[1])
		if err != nil {
			// A path on another volume (Windows drive or share) is outside root.
			if !strings.EqualFold(filepath.VolumeName(pair[0]), filepath.VolumeName(pair[1])) {
				continue
			}
			return fmt.Errorf("resolve protected path: %w", err)
		}
		if rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
			continue
		}
		if ProtectedRelative(rel) {
			return fmt.Errorf("cannot modify protected configuration %q; use an explicitly approved shell command if this change is required", path)
		}
	}
	// An existing protected path may be a link to an otherwise ordinary name.
	for _, names := range [][]string{ProtectedDirs, ProtectedFiles, ProtectedRootFiles} {
		for _, name := range names {
			protected := filepath.Join(root, name)
			if _, err := fsys.Lstat(protected); err != nil {
				continue
			}
			rel, err := filepath.Rel(CanonicalIn(fsys, protected), CanonicalIn(fsys, path))
			if err == nil && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
				return fmt.Errorf("cannot modify protected configuration %q through alias %q", protected, path)
			}
		}
	}
	return nil
}
