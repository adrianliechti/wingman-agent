package shell

import (
	"context"
	"fmt"
	"io"
	"maps"
	"os/exec"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/adrianliechti/wingman-agent/pkg/harness/tool"
)

var approveAll = &tool.Elicitation{Confirm: func(context.Context, string) (bool, error) { return true, nil }}

func startTTYCommand(t *testing.T, m *ExecManager, args map[string]any) tool.Result {
	t.Helper()
	args["tty"] = true
	result, err := executeExecCommand(t.Context(), m, t.TempDir(), approveAll, &Options{DisableSandbox: true}, args)
	if err != nil {
		t.Fatal(err)
	}
	return result
}

// finish returns the output up to the end of the command. A call returns early
// when the command is quiet for a moment.
func finish(t *testing.T, m *ExecManager, result tool.Result, args map[string]any) string {
	t.Helper()
	output := result.Content.Text()
	for range 20 {
		if len(args) == 0 && !strings.Contains(result.Content.Text(), "still running") {
			return output
		}
		next := map[string]any{"session_id": sessionID(t, result), "wait": 5}
		maps.Copy(next, args)
		args = nil
		var err error
		if result, err = executeExecSession(t.Context(), m, approveAll, next); err != nil {
			t.Fatalf("%v after %q", err, output)
		}
		output += result.Content.Text()
	}
	t.Fatalf("the command did not end: %q", output)
	return ""
}

func TestExecTTYShowsPlainText(t *testing.T) {
	m := NewExecManager(nil)
	defer m.CloseAndWait()
	output := finish(t, m, startTTYCommand(t, m, map[string]any{
		"command": `"redirected=$([Console]::IsInputRedirected) width=$([Console]::WindowWidth)"; 1..40 | ForEach-Object { "line   $_" }; ''; Write-Host -ForegroundColor Red 'last'`,
		"wait":    60,
	}), nil)
	want := []string{"redirected=False width=120"}
	for i := range 40 {
		want = append(want, fmt.Sprintf("line   %d", i+1))
	}
	want = append(want, "last", "Command completed")
	lines := strings.Split(output, "\n")
	for _, w := range want {
		found := false
		for len(lines) > 0 && !found {
			found = strings.HasPrefix(strings.TrimRight(lines[0], " "), w)
			lines = lines[1:]
		}
		if !found {
			t.Fatalf("no line %q in %q", w, output)
		}
	}
}

func TestExecTTYTakesInput(t *testing.T) {
	for name, step := range map[string]struct {
		command, ready string
		args           map[string]any
		want           string
	}{
		"line":      {`$name = Read-Host 'name'; "hello $name"`, "name", map[string]any{"input": "Ada\n"}, "hello Ada"},
		"end":       {`'ready'; sort.exe; "sorted"`, "ready", map[string]any{"input": "b\na\n", "eof": true}, "sorted"},
		"interrupt": {`'ready'; ping.exe -n 100 127.0.0.1`, "ready", map[string]any{"input": "\x03"}, "Control-C"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			m := NewExecManager(nil)
			defer m.CloseAndWait()
			result := startTTYCommand(t, m, map[string]any{"command": step.command, "notify_on": step.ready, "wait": 60})
			if output := finish(t, m, result, step.args); !strings.Contains(output, step.want) {
				t.Errorf("output = %q", output)
			}
		})
	}
}

func TestExecTTYStopsTheCommand(t *testing.T) {
	m := NewExecManager(nil)
	defer m.CloseAndWait()
	output := finish(t, m, startTTYCommand(t, m, map[string]any{"command": "ping.exe -n 100 127.0.0.1", "timeout": 3, "wait": 60}), nil)
	if !strings.Contains(output, "timeout") {
		t.Errorf("output = %q", output)
	}
}

func TestTTYEndsAfterItsStop(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	cmd := exec.CommandContext(ctx, "ping.exe", "-n", "100", "127.0.0.1")
	var stopped atomic.Bool
	cmd.Cancel = func() error {
		err := cmd.Process.Kill()
		time.Sleep(200 * time.Millisecond)
		stopped.Store(true)
		return err
	}
	terminal, wait, err := startTTY(ctx, cmd)
	if err != nil {
		t.Fatal(err)
	}
	defer terminal.Close()
	go io.Copy(io.Discard, terminal)
	cancel()
	if err := wait(); err == nil || !stopped.Load() {
		t.Errorf("err = %v, stopped = %v", err, stopped.Load())
	}
}

func TestExecTTYRefusesTheSandbox(t *testing.T) {
	t.Setenv(workspaceSandboxActiveEnv, "")
	m := NewExecManager(nil)
	defer m.CloseAndWait()
	ask := &tool.Elicitation{Confirm: func(context.Context, string) (bool, error) {
		t.Error("asked for a command that cannot run")
		return false, nil
	}}
	_, err := executeExecCommand(t.Context(), m, t.TempDir(), ask, &Options{}, map[string]any{"command": "echo x", "tty": true})
	if err == nil || !strings.Contains(err.Error(), "require_escalated") {
		t.Errorf("err = %v", err)
	}
}
