//go:build linux

package shell

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
)

func platformSandboxCommand(shell, command, workingDir string, policy sandboxPolicy) (string, []string, error) {
	if _, err := sandboxSeccompFilter(); err != nil {
		return "", nil, err
	}
	bwrap, err := findBubblewrap(slices.Concat(policy.WritableRoots, policy.SharedTemp))
	if err != nil {
		return "", nil, err
	}
	exe, err := os.Executable()
	if err != nil {
		return "", nil, err
	}
	args := bubblewrapArgs(shell, command, workingDir, policy)
	network := "isolated"
	if policy.Network {
		network = "network"
	}
	// The helper installs seccomp before executing any model-generated code.
	shellAt := len(args) - 1 - len(shellArguments(shell, command))
	return bwrap, slices.Insert(args, shellAt, exe, linuxSandboxHelper, network), nil
}

func bubblewrapArgs(shell, command, workingDir string, policy sandboxPolicy) []string {
	args := []string{
		"--die-with-parent",
		"--new-session",
		"--unshare-user",
		"--unshare-pid",
		"--unshare-ipc",
		"--unshare-uts",
	}
	if !policy.Network {
		args = append(args, "--unshare-net")
	}
	args = append(args,
		"--cap-drop", "ALL",
		"--ro-bind", "/", "/",
		"--dev", "/dev",
		"--proc", "/proc",
	)
	// Shared temp goes first so the binds below stay on top of it.
	for _, dir := range policy.SharedTemp {
		args = append(args, "--bind", dir, dir)
	}
	for _, root := range policy.WritableRoots {
		args = append(args, "--bind", root, root)
	}
	// Mounts can only cover paths that exist, so nested or not-yet-created ones
	// stay writable on Linux, and a link itself can be replaced.
	for _, root := range sandboxProtectedRoots(policy) {
		for _, path := range mountableProtectedPaths(root) {
			args = append(args, "--ro-bind", path, path)
		}
	}
	for _, path := range policy.ReadOnly {
		args = append(args, "--ro-bind", path, path)
	}
	for _, path := range policy.DenyRead {
		if info, err := os.Stat(path); err == nil && info.IsDir() {
			args = append(args, "--tmpfs", path)
		} else {
			args = append(args, "--ro-bind", "/dev/null", path)
		}
	}
	return append(append(args, "--chdir", workingDir, "--", shell), shellArguments(shell, command)...)
}

func findBubblewrap(writableRoots []string) (string, error) {
	// Sandboxed commands could plant a bwrap in a writable root that a later command runs unsandboxed.
	trusted := func(path string) bool {
		for _, root := range writableRoots {
			if pathWithin(root, path) {
				return false
			}
		}
		return true
	}
	for _, candidate := range []string{"/usr/bin/bwrap", "/bin/bwrap", "/usr/local/bin/bwrap"} {
		path := canonicalPath(candidate)
		if info, err := os.Stat(path); err == nil && !info.IsDir() && trusted(path) {
			return path, nil
		}
	}

	path, err := exec.LookPath("bwrap")
	if err != nil {
		return "", fmt.Errorf("workspace shell sandbox requires bubblewrap (bwrap): %w", err)
	}
	path, err = filepath.Abs(path)
	if err != nil {
		return "", fmt.Errorf("resolve bubblewrap path: %w", err)
	}
	path = canonicalPath(path)
	if !trusted(path) {
		return "", fmt.Errorf("refusing bubblewrap executable from writable sandbox root: %s", path)
	}
	return path, nil
}
