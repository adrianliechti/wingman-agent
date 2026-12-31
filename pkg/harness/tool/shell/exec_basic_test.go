package shell

import (
	"context"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/adrianliechti/wingman-agent/pkg/harness/tool"
)

func runExec(t *testing.T, command string) tool.Result {
	t.Helper()
	manager := NewExecManager(nil)
	t.Cleanup(manager.Close)
	approve := &tool.Elicitation{Confirm: func(context.Context, string) (bool, error) { return true, nil }}
	result, err := ExecTools(manager, t.TempDir(), approve, &Options{DisableSandbox: true})[0].Execute(context.Background(), map[string]any{
		"command": command,
		"wait":    10,
	})
	if err != nil {
		t.Fatalf("exec failed: %v", err)
	}
	return result
}

func sessionID(t *testing.T, result tool.Result) int {
	t.Helper()
	id, ok := result.Metadata["session_id"].(int)
	if !ok {
		t.Fatalf("result has no session id: %+v", result)
	}
	return id
}

func TestExecCommandHandlesShellScriptsAndMergedOutput(t *testing.T) {
	command := `x=hello; for y in world again; do echo "$x $y"; done; echo stderr >&2`
	if runtime.GOOS == "windows" {
		command = `$x = 'hello'; foreach ($y in 'world', 'again') { Write-Output "$x $y" }; [Console]::Error.WriteLine('stderr')`
	}
	result := runExec(t, command)
	for _, want := range []string{"hello world", "hello again", "stderr", "Command completed"} {
		if !strings.Contains(result.Content.Text(), want) {
			t.Fatalf("output %q does not contain %q", result.Content.Text(), want)
		}
	}
}

func TestExecCommandReportsEmptyOutputAndStructuredFailure(t *testing.T) {
	empty := runExec(t, "exit 0")
	if empty.Content.Text() != "Command completed" || empty.IsError {
		t.Fatalf("empty command result = %+v", empty)
	}

	failed := runExec(t, "exit 7")
	if !failed.IsError || failed.Metadata["exit_code"] != 7 || !strings.Contains(failed.Content.Text(), "code 7") {
		t.Fatalf("failed command result = %+v", failed)
	}
}

func TestExecCommandWorkdirAndEnvironment(t *testing.T) {
	workDir := t.TempDir()
	sub := filepath.Join(workDir, "sub")
	if err := os.Mkdir(sub, 0o755); err != nil {
		t.Fatal(err)
	}

	manager := NewExecManager(nil)
	defer manager.Close()
	execTool := ExecTools(manager, workDir, nil, &Options{DisableSandbox: true})[0]
	command, want := "printf '%s|%s' \"$PWD\" \"$GIT_EDITOR\"", "/sub|true"
	if runtime.GOOS == "windows" {
		command, want = `Write-Output "$PWD|$env:GIT_EDITOR"`, `\sub|true`
	}
	result, err := execTool.Execute(context.Background(), map[string]any{
		"command": command,
		"workdir": "sub",
		"wait":    10,
	})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(result.Content.Text(), want) {
		t.Fatalf("unexpected workdir/environment output: %q", result.Content.Text())
	}
	if _, err := execTool.Execute(context.Background(), map[string]any{"command": "pwd", "workdir": "missing"}); err == nil {
		t.Fatal("expected an inaccessible-workdir error")
	}
}

func TestExecCommandElicitsOnlyForDangerousCommands(t *testing.T) {
	workDir := t.TempDir()
	confirmCalls := 0
	elicit := &tool.Elicitation{Confirm: func(context.Context, string) (bool, error) {
		confirmCalls++
		return false, nil
	}}
	manager := NewExecManager(nil)
	defer manager.Close()
	execTool := ExecTools(manager, workDir, elicit, &Options{DisableSandbox: true})[0]

	if _, err := execTool.Execute(context.Background(), map[string]any{"command": "printf hi > out.txt", "wait": 10}); err != nil {
		t.Fatalf("benign command failed: %v", err)
	}
	if confirmCalls != 0 {
		t.Fatalf("benign command prompted %d times", confirmCalls)
	}
	if _, err := execTool.Execute(context.Background(), map[string]any{"command": "rm -rf out.txt", "wait": 10}); err == nil {
		t.Fatal("dangerous command was not denied")
	}
	if confirmCalls != 1 {
		t.Fatalf("dangerous command prompted %d times", confirmCalls)
	}
}

func TestExecCommandTimeoutKillsTheProcess(t *testing.T) {
	manager := NewExecManager(nil)
	defer manager.Close()

	started := time.Now()
	result, err := ExecTools(manager, t.TempDir(), nil, &Options{DisableSandbox: true})[0].Execute(context.Background(), map[string]any{
		"command": "sleep 30",
		"timeout": 1,
		"wait":    20,
	})
	if err != nil {
		t.Fatalf("exec failed: %v", err)
	}
	if elapsed := time.Since(started); elapsed > 10*time.Second {
		t.Fatalf("timeout did not kill the command promptly (took %s)", elapsed)
	}
	if !strings.Contains(result.Content.Text(), "exceeding its 1s timeout") {
		t.Fatalf("result does not report the timeout: %q", result.Content.Text())
	}
}

func TestExecCommandBackgroundsOnceOutputGoesQuiet(t *testing.T) {
	restore := execIdleGrace
	execIdleGrace = 150 * time.Millisecond
	defer func() { execIdleGrace = restore }()

	manager := NewExecManager(nil)
	defer manager.Close()
	execTool := ExecTools(manager, t.TempDir(), nil, &Options{DisableSandbox: true})[0]

	started := time.Now()
	result, err := execTool.Execute(context.Background(), map[string]any{
		"command": "echo listening; sleep 30",
		"wait":    20,
	})
	if err != nil {
		t.Fatalf("exec failed: %v", err)
	}
	if elapsed := time.Since(started); elapsed > 5*time.Second {
		t.Fatalf("idle command was not backgrounded promptly (took %s)", elapsed)
	}
	for _, want := range []string{"listening", "Started and idle", "session_id"} {
		if !strings.Contains(result.Content.Text(), want) {
			t.Fatalf("output %q does not contain %q", result.Content.Text(), want)
		}
	}

	// A command that has printed nothing is still working, so the idle grace
	// must not background it before it finishes.
	quiet, err := execTool.Execute(context.Background(), map[string]any{
		"command": "sleep 1; echo done",
		"wait":    20,
	})
	if err != nil {
		t.Fatalf("exec failed: %v", err)
	}
	if !strings.Contains(quiet.Content.Text(), "done") || !strings.Contains(quiet.Content.Text(), "Command completed") {
		t.Fatalf("silent command was backgrounded instead of completing: %q", quiet.Content.Text())
	}
}

func TestSanitizeOutput(t *testing.T) {
	in := "\x1b[?2026h\x1b[2Kprogress 50%\rprogress 100%\nplain\r\n"
	if got := sanitizeOutput(in); got != "progress 100%\nplain\n" {
		t.Fatalf("sanitized output = %q", got)
	}
}

func TestSanitizeOutputKeepsLastNonEmptySegment(t *testing.T) {
	for in, want := range map[string]string{
		"progress\r\r": "progress",
		"a\rb\r\r\r":   "b",
		"\r\r":         "",
		"x\ry\nz\r":    "y\nz",
	} {
		if got := sanitizeOutput(in); got != want {
			t.Errorf("sanitizeOutput(%q) = %q, want %q", in, got, want)
		}
	}
}
