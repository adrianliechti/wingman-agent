package shell

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"strings"
	"time"

	"github.com/adrianliechti/wingman-agent/pkg/harness/tool"
	"github.com/adrianliechti/wingman-agent/pkg/layout"
	"github.com/adrianliechti/wingman-agent/pkg/vfs"
)

// errForceStop as a command context's cancel cause skips the SIGTERM grace period.
var errForceStop = errors.New("command force-stopped")

func safetyGuardLine(elicit *tool.Elicitation) string {
	if elicit == nil || (elicit.Confirm == nil && elicit.Review == nil) {
		return "- No approver. Risky commands and permission requests will be rejected."
	}
	return "- Request approval per command. Never bypass denials with other tools, syntax or modes."
}

func sandboxGuideLine(opts *Options) string {
	protection := "Read-only in project roots: " + protectedPathsText() + ". Private temp permits configuration fixtures."
	if runtime.GOOS == "darwin" {
		protection += " Cannot rename or remove containing directories."
	} else {
		protection += " Never bypass these restrictions with new or nested paths, even when unenforced."
	}
	credentials := ""
	if opts == nil || !opts.ReadCredentials {
		credentials = " Commands cannot read the credential stores " + hiddenCredentialsText() + "."
	}
	return strings.Join([]string{
		"- OS sandbox." + credentials + " " + protection,
		"- Keep HOME and caches. Ignore Go stat cache warnings. Redirect only failing disposable caches to private temp.",
		"- Sandbox denials during wait can prompt for an entire-command retry with broader access. Isolate non-repeatable steps. Validation never auto-retries.",
	}, "\n")
}

// sandboxDenialHints are the OS errors of a blocked write or read, including the
// Windows spelling, and ssh failing to read its hidden known hosts.
var sandboxDenialHints = []string{"operation not permitted", "permission denied", "read-only file system", "is denied", "host key verification failed"}

// offlineDenialHints are the name-resolution and routing failures of a sandbox without IP networking, such as git push.
var offlineDenialHints = []string{"could not resolve host", "temporary failure in name resolution", "name or service not known", "nodename nor servname", "getaddrinfo", "network is unreachable", "no such host"}

// Go reports its read-only module cache with this warning and carries on, so it never explains a failure.
var benignDenialPrefixes = []string{"go: writing stat cache:"}

// sandboxLauncherPrefixes start the errors of a sandbox that failed to start;
// the command never ran, so running it outside the sandbox is no remedy.
var sandboxLauncherPrefixes = []string{"bwrap:", "sandbox-exec:", "wingman sandbox:"}

// isOfflineDenial reports a denial line that shows only a missing network:
// a name-resolution or routing failure, with no blocked file access.
func isOfflineDenial(line string) bool {
	lower := strings.ToLower(line)
	contains := func(hint string) bool { return strings.Contains(lower, hint) }
	return slices.ContainsFunc(offlineDenialHints, contains) && !slices.ContainsFunc(sandboxDenialHints, contains)
}

// hostCredentialCommand matches commands that authenticate as the user: Git
// remote operations, gh, and the ssh family. The sandbox hides their keys and
// tokens, so network access alone would only move the failure.
var hostCredentialCommand = regexp.MustCompile(`(?:^|[;&|(])\s*(?:[A-Za-z_][A-Za-z0-9_]*=\S*\s+)*(?:git\s+(?:[^;&|]*\s)?(?:push|pull|fetch|clone|ls-remote|submodule)|gh|ssh|scp|sftp|rsync)(?:\s|$)`)

func usesHostCredentials(command string) bool {
	return hostCredentialCommand.MatchString(command)
}

// sandboxDenial returns the first output line suggesting the sandbox blocked a failed command, or "".
func sandboxDenial(output string, err error, network bool) string {
	// Like Codex, skip usage errors (2) and commands that cannot run or were not found (126, 127).
	exitErr, ok := errors.AsType[exitCoder](err)
	if !ok || exitErr.ExitCode() <= 0 || slices.Contains([]int{2, 126, 127}, exitErr.ExitCode()) {
		return ""
	}
	for line := range strings.Lines(output) {
		if slices.ContainsFunc(sandboxLauncherPrefixes, func(prefix string) bool { return strings.HasPrefix(line, prefix) }) {
			return ""
		}
	}
	hints := sandboxDenialHints
	if !network {
		hints = slices.Concat(sandboxDenialHints, offlineDenialHints)
	}
	for line := range strings.Lines(output) {
		lower := strings.ToLower(line)
		if slices.ContainsFunc(benignDenialPrefixes, func(prefix string) bool { return strings.HasPrefix(strings.TrimSpace(lower), prefix) }) {
			continue
		}
		if slices.ContainsFunc(hints, func(hint string) bool { return strings.Contains(lower, hint) }) {
			line = strings.TrimSpace(line)
			if runes := []rune(line); len(runes) > 300 {
				line = string(runes[:300]) + "…"
			}
			return line
		}
	}
	return ""
}

func resolveWorkdir(workDir string, args map[string]any, opts *Options) (string, error) {
	value, _ := args["workdir"].(string)
	value = strings.TrimSpace(value)

	if value == "" {
		return workDir, nil
	}

	value = layout.ExpandHome(opts.files(), value)
	if !vfs.IsAbs(value) {
		value = filepath.Join(workDir, value)
	}
	value = filepath.Clean(value)

	info, err := opts.files().Stat(value)
	if err != nil || !info.IsDir() {
		return "", fmt.Errorf("workdir %q is not an accessible directory", value)
	}
	if workspaceSandboxEnabled(opts) && args["sandbox_permissions"] != "require_escalated" {
		// executionOptions has already merged validated per-command grants into opts.
		roots := opts.writableRoots(workDir)
		if opts != nil && opts.SharedTemp {
			roots = append(roots, sharedTempDirs()...)
		}
		if !slices.ContainsFunc(roots, func(root string) bool { return pathWithin(root, canonicalPath(value)) || pathWithin(root, value) }) {
			return "", fmt.Errorf("workdir %q is outside sandbox workspace %q and configured writable roots", value, workDir)
		}
	}

	return value, nil
}

// Command runs user-authored scripts, such as `!` commands and hooks, outside the sandbox.
func Command(ctx context.Context, command, workingDir string) *exec.Cmd {
	cmd, _ := buildCommandWithEnvironment(ctx, command, workingDir, os.Environ(), nil)
	return cmd
}

// RunHook runs a user-approved hook with its declared environment. Only
// native hooks inherit the process environment.
func RunHook(ctx context.Context, in Interpreter, script Script, environment map[string]string) error {
	policy := EnvironmentPolicy{Replace: environment}
	if in != nil {
		script.Env = policy.Filter(nil)
		return in.Run(ctx, script)
	}
	cmd := Command(ctx, script.Command, script.Dir)
	cmd.Env = policy.Filter(cmd.Env)
	cmd.Stdin = bytes.NewReader(script.Input)
	cmd.Stdout, cmd.Stderr = script.Stdout, script.Stderr
	return cmd.Run()
}

// ToolCommand applies the environment policy and workspace sandbox for model-generated scripts.
func ToolCommand(ctx context.Context, command, workspaceDir, workingDir string, opts *Options) (*exec.Cmd, error) {
	return buildToolCommand(ctx, command, workspaceDir, workingDir, opts, false)
}

func ensurePrivateTemp(opts *Options) error {
	if opts == nil || opts.TempDir == "" {
		return nil
	}
	// An earlier command may have removed private temp or replaced it with a link, whose target the sandbox would grant.
	files := opts.files()
	if info, err := files.Lstat(opts.TempDir); err == nil && info.Mode().Type() != os.ModeDir {
		if err := files.Remove(opts.TempDir); err != nil {
			return fmt.Errorf("replace private temp: %w", err)
		}
	}
	if err := vfs.MkdirAll(files, opts.TempDir, 0o700); err != nil {
		return fmt.Errorf("create private temp: %w", err)
	}
	return nil
}

func buildToolCommand(ctx context.Context, command, workspaceDir, workingDir string, opts *Options, escalated bool) (*exec.Cmd, error) {
	if opts.interpreter() != nil {
		return nil, errors.New("cannot start a native command for an interpreter")
	}
	if err := ensurePrivateTemp(opts); err != nil {
		return nil, err
	}
	var sandbox *sandboxOptions
	if workspaceSandboxEnabled(opts) && !escalated {
		sandbox = &sandboxOptions{WorkspaceDir: workspaceDir}
		if opts != nil {
			sandbox.ExtraWritableRoots = append([]string(nil), opts.ExtraWritableRoots...)
			sandbox.TempDir = opts.TempDir
			sandbox.Network = opts.Network
			sandbox.SharedTemp = opts.SharedTemp
			sandbox.DisableLoopback = opts.DisableLoopback
			sandbox.ReadCredentials = opts.ReadCredentials
		}
		// The native Windows sandbox assigns each environment private TEMP/TMP
		// storage; a per-command root would also defeat environment reuse.
		if sandbox.TempDir == "" && runtime.GOOS != "windows" {
			dir, err := os.MkdirTemp("", "wingman-command-")
			if err != nil {
				return nil, fmt.Errorf("create private sandbox temp: %w", err)
			}
			sandbox.TempDir = canonicalPath(dir)
			context.AfterFunc(ctx, func() { _ = os.RemoveAll(dir) })
		}
	}
	environment := environmentTrace(ctx, environmentForTools(opts, escalated))
	if sandbox == nil && opts != nil {
		environment = environmentWithTemp(environment, opts.TempDir)
	}
	if sandbox != nil && !sandbox.Network {
		environment = environmentOffline(environment)
	}
	if sandbox != nil {
		environment = environmentReadOnlyCaches(environment)
	}
	return buildCommandWithEnvironment(ctx, command, workingDir, environment, sandbox)
}

// powerShellScript has PowerShell print UTF-8 and exit with the code of the
// command. By itself, -Command turns every failure of a program into 1, and a
// hook that blocks a call with 2 would not block it.
func powerShellScript(command string) string {
	return "[Console]::OutputEncoding = [System.Text.Encoding]::UTF8; " + command +
		"\nif ($?) { exit 0 }\nif ($LASTEXITCODE) { exit $LASTEXITCODE }\nexit 1"
}

func buildCommandWithEnvironment(ctx context.Context, command, workingDir string, environment []string, sandbox *sandboxOptions) (*exec.Cmd, error) {
	var cmd *exec.Cmd
	if sandbox != nil {
		environment = environmentWithTemp(environment, sandbox.TempDir)
	}

	if runtime.GOOS == "windows" {
		ps := findPowerShell()

		wrapped := powerShellScript(command)
		if sandbox == nil {
			cmd = exec.CommandContext(ctx, ps, "-NoProfile", "-NoLogo", "-NonInteractive", "-Command", wrapped)
		} else {
			var err error
			if cmd, err = buildSandboxedCommand(ctx, ps, wrapped, workingDir, *sandbox); err != nil {
				return nil, err
			}
			environment = setEnvironment(environment, workspaceSandboxActiveEnv, "1")
		}
	} else {
		shell := os.Getenv("SHELL")
		if shell == "" {
			shell = "/bin/sh"
		}
		if sandbox == nil {
			cmd = exec.CommandContext(ctx, shell, shellArguments(shell, command)...)
		} else {
			var err error
			if cmd, err = buildSandboxedCommand(ctx, shell, command, workingDir, *sandbox); err != nil {
				return nil, err
			}
			environment = setEnvironment(environment, workspaceSandboxActiveEnv, "1")
		}
	}

	cmd.WaitDelay = 2 * time.Second
	cmd.Dir = workingDir
	cmd.Env = setEnvironment(environment, "GIT_EDITOR", "true")
	cmd.Env = setEnvironment(cmd.Env, "WINGMAN", "1")

	setupProcessGroup(cmd)

	cmd.Cancel = func() error { return stopProcessGroup(cmd, context.Cause(ctx)) }

	return cmd, nil
}

// Models write globs for sh and bash, which pass an unmatched pattern through; zsh aborts the command instead.
func shellArguments(shell, command string) []string {
	if filepath.Base(shell) == "zsh" {
		return []string{"-o", "nonomatch", "-c", command}
	}
	return []string{"-c", command}
}

// sandboxOptions sets the workspace boundary and any extra writable roots, such as project memory.
type sandboxOptions struct {
	WorkspaceDir       string
	ExtraWritableRoots []string
	TempDir            string
	Network            bool
	SharedTemp         bool
	DisableLoopback    bool
	ReadCredentials    bool
}

func findPowerShell() string {
	if ps, err := exec.LookPath("pwsh"); err == nil {
		return ps
	}
	return "powershell"
}
