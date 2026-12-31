//go:build !windows

package shell

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"
)

// Ported from pi's bash tool tests: a command killed by a signal is an error
// result that keeps the output produced before the kill and reports the
// termination instead of inventing an exit code.
func TestExecCommandReportsSignalTerminationWithPartialOutput(t *testing.T) {
	result := runExec(t, `printf 'before-kill\n'; kill -KILL $$`)
	if !result.IsError || !strings.Contains(result.Content.Text(), "before-kill") || !strings.Contains(result.Content.Text(), "Command terminated (signal: killed)") {
		t.Fatalf("signal-killed result = %+v", result)
	}
	if code, ok := result.Metadata["exit_code"].(int); !ok || code >= 0 {
		t.Fatalf("exit_code = %v, want a negative signal placeholder", result.Metadata["exit_code"])
	}
}

// A clean exit stays clean while a leftover child holds the pipes, even past the timeout; the child is stopped.
func TestExecCommandReportsExitStatusPastLeftoverChild(t *testing.T) {
	for _, timeout := range []int{0, 1} {
		t.Run(fmt.Sprintf("timeout=%d", timeout), func(t *testing.T) {
			m := NewExecManager(nil)
			defer m.Close()
			result, err := executeExecCommand(t.Context(), m, t.TempDir(), nil, &Options{DisableSandbox: true}, map[string]any{
				"command": `sleep 30 & echo "child $!"; echo hi`, "wait": 20, "timeout": timeout,
			})
			if err != nil {
				t.Fatal(err)
			}
			text := result.Content.Text()
			match := regexp.MustCompile(`child (\d+)`).FindStringSubmatch(text)
			if match == nil {
				t.Fatalf("no child pid in %q", text)
			}
			pid, _ := strconv.Atoi(match[1])
			t.Cleanup(func() { _ = syscall.Kill(pid, syscall.SIGKILL) })
			if result.IsError || result.Metadata["exit_code"] != 0 || !strings.Contains(text, "hi") ||
				!strings.Contains(text, "Command completed; stopped the background processes it left running") {
				t.Fatalf("result = %+v", result)
			}
			waitGone(t, pid)
		})
	}
}

func TestExecKillLetsTheCommandHandleSIGTERM(t *testing.T) {
	restore := processStopGrace
	processStopGrace = 300 * time.Millisecond
	defer func() { processStopGrace = restore }()

	for _, tc := range []struct {
		name, command string
		marker        bool
	}{
		{"trap runs", `trap 'echo cleaned > marker; exit 0' TERM; echo ready; while :; do sleep 0.1; done`, true},
		{"ignored TERM is killed after the grace", `trap '' TERM; echo ready; sleep 30`, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			m := NewExecManager(nil)
			defer m.Close()
			out, err := executeExecCommand(t.Context(), m, dir, nil, &Options{DisableSandbox: true}, map[string]any{"command": tc.command, "wait": 1})
			if err != nil || !strings.Contains(out.Content.Text(), "ready") {
				t.Fatalf("start = %+v, %v", out, err)
			}
			id := sessionID(t, out)
			started := time.Now()
			out, err = executeExecSession(t.Context(), m, nil, map[string]any{"session_id": id, "kill": true})
			if err != nil || !strings.Contains(out.Content.Text(), fmt.Sprintf("Session %d killed", id)) {
				t.Fatalf("kill = %+v, %v", out, err)
			}
			marker, _ := os.ReadFile(filepath.Join(dir, "marker"))
			if got := strings.TrimSpace(string(marker)) == "cleaned"; got != tc.marker {
				t.Fatalf("TERM trap ran = %t, want %t", got, tc.marker)
			}
			if elapsed := time.Since(started); !tc.marker && elapsed < processStopGrace {
				t.Fatalf("killed after %s, before the %s grace", elapsed, processStopGrace)
			}
		})
	}
}

func waitGone(t *testing.T, pid int) {
	t.Helper()
	for deadline := time.Now().Add(5 * time.Second); time.Now().Before(deadline); time.Sleep(20 * time.Millisecond) {
		if errors.Is(syscall.Kill(pid, 0), syscall.ESRCH) {
			return
		}
	}
	t.Fatalf("process %d is still running", pid)
}

// needSandbox has nothing to check here: the tests try their backend out.
func needSandbox(*testing.T) {}
