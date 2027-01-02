package shell

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"

	"github.com/adrianliechti/wingman-agent/internal/sandboxpolicy"
)

const (
	workspaceSandboxActiveEnv = "WINGMAN_SANDBOX_ACTIVE"
)

// sandboxPolicy is what a platform backend enforces for one command.
type sandboxPolicy struct {
	WritableRoots []string
	// TempDir is the command's private temporary directory; protected-config
	// subpath rules do not apply beneath it so tools and tests can stage VCS or
	// agent fixtures inside $TMPDIR.
	TempDir string
	// ProtectedRoot keeps editor and agent configuration read-only beneath the workspace.
	ProtectedRoot string
	// ReadOnly keeps readable credential stores inside writable roots immutable.
	ReadOnly []string
	// DenyRead hides existing credential paths.
	DenyRead []string
	Network  bool
	// Loopback lets commands without Network use the host's loopback
	// interface, so their own servers and tests work. Only macOS consults it:
	// Linux commands without Network have a loopback of their own.
	Loopback bool
	// SharedTemp lists the host's shared temporary directories when they are
	// writable. Like TempDir they carry no protected-configuration rules.
	SharedTemp []string
}

// Writes here would later run code outside the sandbox: through editors, direnv, shells, or agent config.
var (
	protectedDirs      = sandboxpolicy.ProtectedDirs
	protectedFiles     = sandboxpolicy.ProtectedFiles
	protectedRootFiles = sandboxpolicy.ProtectedRootFiles
)

func existingProtectedPaths(root string) []string {
	if root == "" {
		return nil
	}
	var paths []string
	for _, name := range slices.Concat(protectedDirs, protectedFiles, protectedRootFiles) {
		path := filepath.Join(root, name)
		if _, err := os.Lstat(path); err == nil {
			paths = append(paths, path)
			// Also protect a symlink's destination when it has another writable
			// name. A deny on the link spelling alone does not cover that alias.
			if target := canonicalPath(path); target != path && !slices.Contains(paths, target) {
				paths = append(paths, target)
			}
		}
	}
	return paths
}

// mountableProtectedPaths names the protected paths of root for a bind mount.
// Bubblewrap cannot mount onto a link with an absolute target, so a link is
// replaced by what it points to, and one that points nowhere is left out.
func mountableProtectedPaths(root string) []string {
	var paths []string
	for _, path := range existingProtectedPaths(root) {
		target, err := filepath.EvalSymlinks(path)
		if err == nil && !slices.Contains(paths, target) {
			paths = append(paths, target)
		}
	}
	return paths
}

func sandboxProtectedRoots(policy sandboxPolicy) []string {
	var roots []string
	tempDir := ""
	if policy.TempDir != "" {
		tempDir = canonicalPath(policy.TempDir)
	}
	for _, root := range policy.WritableRoots {
		if tempDir != "" && strings.EqualFold(root, tempDir) {
			continue
		}
		roots = append(roots, root)
	}
	if policy.ProtectedRoot != "" && !slices.Contains(roots, policy.ProtectedRoot) {
		roots = append(roots, policy.ProtectedRoot)
	}
	return roots
}

// CheckSandbox detects unavailable backends before a session starts. Launch
// errors (for example disabled user namespaces) still fail closed at execution.
func CheckSandbox(workspace string) error {
	if !workspaceSandboxEnabled(nil) {
		return nil
	}
	workspace = canonicalPath(workspace)
	if err := validateWritableRoot(workspace, true); err != nil {
		return err
	}
	return platformSandboxCheck(workspace, sandboxPolicy{WritableRoots: []string{workspace}, ProtectedRoot: workspace})
}

// Only the workspace selected by the user may be home or a Windows drive.
// A command cannot request either as an additional write grant.
func validateWritableRoot(root string, isWorkspace bool) error {
	if !filepath.IsAbs(root) {
		return fmt.Errorf("sandbox writable root %q must be absolute", root)
	}
	home, _ := os.UserHomeDir()
	if home != "" {
		home = canonicalPath(home)
	}
	switch {
	case sandboxpolicy.SamePath(root, canonicalPath(os.TempDir())),
		runtime.GOOS != "windows" && sandboxpolicy.SamePath(root, canonicalPath("/tmp")):
		// Shared temporary storage has a separate host setting.
	case filepath.Dir(root) == root:
		if isWorkspace && isWindowsDriveRoot(root) {
			return nil
		}
	case home != "" && sandboxpolicy.SpelledWithin(root, home):
		if isWorkspace && sandboxpolicy.SamePath(root, home) {
			return nil
		}
	default:
		return nil
	}
	return fmt.Errorf("refusing broad writable root %q; choose a project or dedicated temporary directory", root)
}

func isWindowsDriveRoot(path string) bool {
	return runtime.GOOS == "windows" && len(path) == 3 && path[1:] == `:\` &&
		(('A' <= path[0] && path[0] <= 'Z') || ('a' <= path[0] && path[0] <= 'z'))
}

// credentialPaths returns the existing credential stores sandboxed commands
// must keep read-only or hidden, depending on the host's credential setting.
func credentialPaths() []string {
	return sandboxpolicy.CredentialPaths()
}

// Normal mode uses an OS boundary. Disabling it is an explicit host setting.
func workspaceSandboxEnabled(opts *Options) bool {
	// Native sandboxes are inherited by descendants. Avoid trying to apply a
	// second Seatbelt profile or Bubblewrap namespace when a sandboxed command
	// starts another Wingman shell runner.
	if os.Getenv(workspaceSandboxActiveEnv) == "1" {
		return false
	}
	return opts == nil || !opts.DisableSandbox && opts.Interpreter == nil
}

func pathWithin(root, candidate string) bool {
	root = canonicalPath(root)
	candidate = canonicalPath(candidate)

	rel, err := filepath.Rel(root, candidate)
	if err != nil {
		return false
	}
	return rel == "." || (rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator)))
}

func canonicalPath(path string) string {
	return sandboxpolicy.Canonical(path)
}

func buildSandboxedCommand(ctx context.Context, shell, command, workingDir string, opts sandboxOptions) (*exec.Cmd, error) {
	workspaceDir := canonicalPath(opts.WorkspaceDir)
	workingDir = canonicalPath(workingDir)
	for label, path := range map[string]string{
		"workspace": workspaceDir,
		"workdir":   workingDir,
	} {
		info, err := os.Stat(path)
		if err != nil || !info.IsDir() {
			return nil, fmt.Errorf("sandbox %s %q is not an accessible directory", label, path)
		}
	}
	roots := writableRootsFor(workspaceDir, opts.ExtraWritableRoots, opts.TempDir)
	var sharedTemp []string
	if opts.SharedTemp {
		sharedTemp = sharedTempDirs()
	}
	if !slices.ContainsFunc(slices.Concat(roots, sharedTemp), func(root string) bool { return pathWithin(root, workingDir) }) {
		return nil, fmt.Errorf("workdir %q is outside sandbox workspace %q", workingDir, workspaceDir)
	}

	shellPath, err := exec.LookPath(shell)
	if err != nil {
		return nil, fmt.Errorf("resolve sandbox shell %q: %w", shell, err)
	}
	// Keep the link name: multi-call binaries such as busybox dispatch on argv[0].
	if shell, err = filepath.Abs(shellPath); err != nil {
		return nil, fmt.Errorf("resolve sandbox shell %q: %w", shellPath, err)
	}

	tempDir := ""
	if opts.TempDir != "" {
		tempDir = canonicalPath(opts.TempDir)
	}
	policy := sandboxPolicy{
		WritableRoots: roots,
		TempDir:       tempDir,
		ProtectedRoot: workspaceDir,
		Network:       opts.Network,
		Loopback:      !opts.DisableLoopback,
		SharedTemp:    sharedTemp,
	}
	for _, root := range policy.WritableRoots {
		if root != workspaceDir && tempDir != "" && strings.EqualFold(root, tempDir) {
			continue
		}
		if err := validateWritableRoot(root, root == workspaceDir); err != nil {
			return nil, err
		}
	}
	if !opts.ReadCredentials {
		policy.DenyRead = credentialPaths()
	} else {
		for _, path := range credentialPaths() {
			if slices.ContainsFunc(roots, func(root string) bool { return sandboxpolicy.SpelledWithin(root, path) }) {
				policy.ReadOnly = append(policy.ReadOnly, path)
			}
		}
	}
	path, args, err := platformSandboxCommand(shell, command, workingDir, policy)
	if err != nil {
		return nil, err
	}
	return exec.CommandContext(ctx, path, args...), nil
}

// sharedTempDirs returns the temporary directories every program of the user
// shares: /tmp and the per-user directory that TMPDIR names outside the sandbox.
func sharedTempDirs() []string {
	if runtime.GOOS == "windows" {
		return nil
	}
	var dirs []string
	for _, dir := range []string{"/tmp", os.TempDir()} {
		dir = canonicalPath(dir)
		if info, err := os.Stat(dir); err == nil && info.IsDir() && !slices.Contains(dirs, dir) {
			dirs = append(dirs, dir)
		}
	}
	return dirs
}

// writableRootsFor lists the workspace, extra roots and private temp; missing extra roots are skipped.
func writableRootsFor(workspaceDir string, extraWritableRoots []string, tempDir string) []string {
	writableRoots := []string{canonicalPath(workspaceDir)}
	for _, path := range append(slices.Clone(extraWritableRoots), tempDir) {
		if path == "" {
			continue
		}
		path = canonicalPath(path)
		if info, err := os.Stat(path); err == nil && info.IsDir() && !slices.Contains(writableRoots, path) {
			writableRoots = append(writableRoots, path)
		}
	}
	return writableRoots
}

func (opts *Options) writableRoots(workspace string) []string {
	if opts == nil {
		return writableRootsFor(workspace, nil, "")
	}
	return writableRootsFor(workspace, opts.ExtraWritableRoots, opts.TempDir)
}
