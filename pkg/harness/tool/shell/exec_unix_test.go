//go:build !windows

package shell

import (
	"bytes"
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/adrianliechti/wingman-agent/pkg/harness/tool"
)

func TestExecValidationMetadataKeepsWorkdirThroughPolling(t *testing.T) {
	dir := t.TempDir()
	subdir := filepath.Join(dir, "package")
	if err := os.Mkdir(subdir, 0755); err != nil {
		t.Fatal(err)
	}
	m := NewExecManager(nil)
	defer m.Close()
	command := `read input; test "$input" = done`
	started, err := executeExecCommand(t.Context(), m, dir, nil, nil, map[string]any{
		"command": command, "workdir": "package", "validation": true, "wait": 0,
	})
	if err != nil {
		t.Fatal(err)
	}
	id := sessionID(t, started)
	pending, err := executeExecSession(t.Context(), m, nil, map[string]any{"session_id": id, "wait": 0})
	if err != nil {
		t.Fatal(err)
	}
	completed, err := executeExecSession(t.Context(), m, nil, map[string]any{"session_id": id, "input": "done\n", "wait": 10})
	if err != nil {
		t.Fatal(err)
	}
	for _, result := range []tool.Result{started, pending, completed} {
		if result.Metadata["session_id"] != id || result.Metadata["command"] != command || result.Metadata["workdir"] != subdir || result.Metadata["validation"] != true {
			t.Fatalf("lost validation attribution: %+v", result)
		}
	}
	if started.Metadata["exit_code"] != nil || pending.Metadata["exit_code"] != nil || completed.Metadata["exit_code"] != 0 {
		t.Fatalf("exit codes: started=%v, pending=%v, completed=%v", started.Metadata, pending.Metadata, completed.Metadata)
	}
}

func TestExecCommandCompletes(t *testing.T) {
	m := NewExecManager(nil)
	defer m.Close()

	out, err := executeExecCommand(context.Background(), m, t.TempDir(), nil, nil, map[string]any{
		"command": "echo hello",
	})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out.Content.Text(), "hello") {
		t.Fatalf("output = %q", out.Content.Text())
	}
	if !strings.Contains(out.Content.Text(), "Command completed") {
		t.Fatalf("output = %q", out.Content.Text())
	}
	if len(m.sessions) != 0 {
		t.Fatal("expected no running sessions")
	}
}

func TestExecCommandCanStartInPrivateTempWithoutApproval(t *testing.T) {
	m := NewExecManager(nil)
	defer m.Close()
	workspace, tempDir := t.TempDir(), t.TempDir()
	result, err := executeExecCommand(t.Context(), m, workspace, nil, &Options{TempDir: tempDir}, map[string]any{
		"command": "pwd", "workdir": tempDir,
	})
	if err != nil || result.IsError || !strings.Contains(result.Content.Text(), canonicalPath(tempDir)) {
		t.Fatalf("private temp workdir failed: %v %s", err, result.Content.Text())
	}
}

func TestExecCommandExitCode(t *testing.T) {
	m := NewExecManager(nil)
	defer m.Close()

	out, err := executeExecCommand(context.Background(), m, t.TempDir(), nil, nil, map[string]any{
		"command": "exit 3",
	})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out.Content.Text(), "Command exited with code 3") || !out.IsError || out.Metadata["exit_code"] != 3 {
		t.Fatalf("output = %+v", out)
	}
}

func TestExecCommandBackgroundPollKill(t *testing.T) {
	m := NewExecManager(nil)
	defer m.Close()

	ctx := context.Background()

	out, err := executeExecCommand(ctx, m, t.TempDir(), nil, nil, map[string]any{
		"command": "echo started; sleep 30",
		"wait":    1,
	})
	if err != nil {
		t.Fatal(err)
	}
	id := sessionID(t, out)
	if !strings.Contains(out.Content.Text(), "started") || !strings.Contains(out.Content.Text(), fmt.Sprintf("session_id %d", id)) {
		t.Fatalf("output = %q", out.Content.Text())
	}

	out, err = executeExecSession(ctx, m, nil, map[string]any{"session_id": id, "wait": 0})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out.Content.Text(), "no new output") {
		t.Fatalf("output = %q", out.Content.Text())
	}

	out, err = executeExecSession(ctx, m, nil, map[string]any{"session_id": id, "kill": true})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out.Content.Text(), fmt.Sprintf("Session %d killed", id)) {
		t.Fatalf("output = %q", out.Content.Text())
	}

	if _, err := executeExecSession(ctx, m, nil, map[string]any{"session_id": id}); err == nil {
		t.Fatal("expected error for removed session")
	}
}

func TestExecSessionStdin(t *testing.T) {
	m := NewExecManager(nil)
	defer m.Close()

	ctx := context.Background()

	out, err := executeExecCommand(ctx, m, t.TempDir(), nil, nil, map[string]any{
		"command": "cat",
		"wait":    1,
	})
	if err != nil {
		t.Fatal(err)
	}
	id := sessionID(t, out)
	if !strings.Contains(out.Content.Text(), fmt.Sprintf("session_id %d", id)) {
		t.Fatalf("output = %q", out.Content.Text())
	}

	out, err = executeExecSession(ctx, m, nil, map[string]any{"session_id": id, "input": "hello\n", "wait": 1})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out.Content.Text(), "hello") {
		t.Fatalf("output = %q", out.Content.Text())
	}

	out, err = executeExecSession(ctx, m, nil, map[string]any{"session_id": id, "eof": true, "wait": 10})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out.Content.Text(), "Command completed") {
		t.Fatalf("output = %q", out.Content.Text())
	}
}

func TestExecCommandTTY(t *testing.T) {
	m := NewExecManager(nil)
	defer m.Close()

	ctx := context.Background()

	out, err := executeExecCommand(ctx, m, t.TempDir(), nil, nil, map[string]any{
		"command": "[ -t 0 ] && echo isatty || echo notty",
		"tty":     true,
	})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out.Content.Text(), "isatty") {
		t.Fatalf("tty output = %q", out.Content.Text())
	}

	out, err = executeExecCommand(ctx, m, t.TempDir(), nil, nil, map[string]any{
		"command": "[ -t 0 ] && echo isatty || echo notty",
	})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out.Content.Text(), "notty") {
		t.Fatalf("pipe output = %q", out.Content.Text())
	}
}

func TestExecSessionTTYStdinEOF(t *testing.T) {
	m := NewExecManager(nil)
	defer m.Close()

	ctx := context.Background()

	out, err := executeExecCommand(ctx, m, t.TempDir(), nil, nil, map[string]any{
		"command": "cat",
		"tty":     true,
		"wait":    1,
	})
	if err != nil {
		t.Fatal(err)
	}
	id := sessionID(t, out)
	if !strings.Contains(out.Content.Text(), fmt.Sprintf("session_id %d", id)) {
		t.Fatalf("output = %q", out.Content.Text())
	}

	out, err = executeExecSession(ctx, m, nil, map[string]any{"session_id": id, "input": "hello\n", "wait": 1})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out.Content.Text(), "hello") {
		t.Fatalf("output = %q", out.Content.Text())
	}

	out, err = executeExecSession(ctx, m, nil, map[string]any{"session_id": id, "eof": true, "wait": 10})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out.Content.Text(), "Command completed") {
		t.Fatalf("output = %q", out.Content.Text())
	}
}

func TestExecSessionDangerousInputConfirmed(t *testing.T) {
	m := NewExecManager(nil)
	defer m.Close()

	ctx := context.Background()
	confirmCalls := 0

	elicit := &tool.Elicitation{
		Confirm: func(ctx context.Context, message string) (bool, error) {
			confirmCalls++
			return false, nil
		},
	}

	out, err := executeExecCommand(ctx, m, t.TempDir(), elicit, nil, map[string]any{
		"command": "cat",
		"wait":    1,
	})
	if err != nil {
		t.Fatal(err)
	}
	id := sessionID(t, out)
	if !strings.Contains(out.Content.Text(), fmt.Sprintf("session_id %d", id)) {
		t.Fatalf("output = %q", out.Content.Text())
	}

	_, err = executeExecSession(ctx, m, elicit, map[string]any{"session_id": id, "input": "sudo rm -rf /tmp/x\n"})
	if err == nil || !strings.Contains(err.Error(), "denied") {
		t.Fatalf("dangerous stdin not denied: %v", err)
	}
	if confirmCalls != 1 {
		t.Fatalf("confirm called %d times, want 1", confirmCalls)
	}

	if _, err := executeExecSession(ctx, m, elicit, map[string]any{"session_id": id, "input": "hello\n", "wait": 1}); err != nil {
		t.Fatalf("benign stdin failed: %v", err)
	}
	if confirmCalls != 1 {
		t.Fatalf("benign stdin prompted (confirm called %d times)", confirmCalls)
	}
}

// sessionInputGates pairs each execution mode with a line it reviews: inside the
// sandbox only a destructive one, outside it any recursive removal.
var sessionInputGates = map[string]struct {
	opts *Options
	line string
}{
	"sandboxed":   {nil, "rm -rf ./*"},
	"unsandboxed": {&Options{DisableSandbox: true}, "rm -rf /tmp/wingman-marker"},
}

func TestExecSessionDangerousInputCannotBeSplitAcrossWrites(t *testing.T) {
	for name, tc := range sessionInputGates {
		t.Run(name, func(t *testing.T) {
			m := NewExecManager(nil)
			defer m.Close()

			ctx := context.Background()
			confirmCalls := 0
			var approvalMessage string
			elicit := &tool.Elicitation{
				Confirm: func(ctx context.Context, message string) (bool, error) {
					confirmCalls++
					approvalMessage = message
					return false, nil
				},
			}

			out, err := executeExecCommand(ctx, m, t.TempDir(), elicit, tc.opts, map[string]any{
				"command": "cat",
				"wait":    1,
			})
			if err != nil {
				t.Fatal(err)
			}
			id := sessionID(t, out)
			if !strings.Contains(out.Content.Text(), fmt.Sprintf("session_id %d", id)) {
				t.Fatalf("output = %q", out.Content.Text())
			}

			if _, err := executeExecSession(ctx, m, elicit, map[string]any{"session_id": id, "input": tc.line[:1], "wait": 0}); err != nil {
				t.Fatalf("partial input failed: %v", err)
			}
			if confirmCalls != 0 {
				t.Fatalf("partial input prompted before submission (%d calls)", confirmCalls)
			}

			_, err = executeExecSession(ctx, m, elicit, map[string]any{"session_id": id, "input": tc.line[1:] + "\n"})
			if err == nil || !strings.Contains(err.Error(), "denied") {
				t.Fatalf("split dangerous stdin not denied: %v", err)
			}
			if confirmCalls != 1 {
				t.Fatalf("confirm called %d times, want 1", confirmCalls)
			}
			if !strings.Contains(approvalMessage, tc.line) {
				t.Fatalf("approval did not show combined input: %q", approvalMessage)
			}
		})
	}
}

func TestExecSessionPendingInputCheckedBeforeEOFOrCtrlD(t *testing.T) {
	for name, tc := range sessionInputGates {
		t.Run(name, func(t *testing.T) {
			m := NewExecManager(nil)
			defer m.Close()

			ctx := context.Background()
			confirmCalls := 0
			var approvalMessage string
			elicit := &tool.Elicitation{
				Confirm: func(ctx context.Context, message string) (bool, error) {
					confirmCalls++
					approvalMessage = message
					return false, nil
				},
			}

			out, err := executeExecCommand(ctx, m, t.TempDir(), elicit, tc.opts, map[string]any{
				"command": "cat",
				"wait":    1,
			})
			if err != nil {
				t.Fatal(err)
			}
			id := sessionID(t, out)
			if !strings.Contains(out.Content.Text(), fmt.Sprintf("session_id %d", id)) {
				t.Fatalf("output = %q", out.Content.Text())
			}

			if _, err := executeExecSession(ctx, m, elicit, map[string]any{
				"session_id": id,
				"input":      tc.line,
				"wait":       0,
			}); err != nil {
				t.Fatalf("buffering input failed: %v", err)
			}
			if confirmCalls != 0 {
				t.Fatalf("unsubmitted input prompted early (%d calls)", confirmCalls)
			}

			if _, err := executeExecSession(ctx, m, elicit, map[string]any{"session_id": id, "eof": true}); err == nil || !strings.Contains(err.Error(), "denied") {
				t.Fatalf("dangerous pending input was not denied before EOF: %v", err)
			}
			if confirmCalls != 1 || !strings.Contains(approvalMessage, tc.line) {
				t.Fatalf("EOF approval = %q (%d calls)", approvalMessage, confirmCalls)
			}

			if _, err := executeExecSession(ctx, m, elicit, map[string]any{"session_id": id, "input": "\x04"}); err == nil || !strings.Contains(err.Error(), "denied") {
				t.Fatalf("raw Ctrl-D was not denied: %v", err)
			}
			if confirmCalls != 2 {
				t.Fatalf("Ctrl-D confirm called %d times, want 2 total", confirmCalls)
			}
		})
	}
}

// Expansion tricks are the full classifier's business: it reviews them when
// nothing else confines the session.
func TestExecSessionPromptTransformationAcrossStateAndWrites(t *testing.T) {
	m := NewExecManager(nil)
	defer m.Close()

	ctx := context.Background()
	confirmCalls := 0
	var approvalMessage string
	elicit := &tool.Elicitation{
		Confirm: func(ctx context.Context, message string) (bool, error) {
			confirmCalls++
			approvalMessage = message
			return false, nil
		},
	}

	out, err := executeExecCommand(ctx, m, t.TempDir(), elicit, &Options{DisableSandbox: true}, map[string]any{
		"command": "cat",
		"wait":    1,
	})
	if err != nil {
		t.Fatal(err)
	}
	id := sessionID(t, out)
	if !strings.Contains(out.Content.Text(), fmt.Sprintf("session_id %d", id)) {
		t.Fatalf("output = %q", out.Content.Text())
	}

	for _, input := range []string{`a='$'` + "\n", `b="$a(touch /tmp/wingman-marker)"` + "\n", `echo ${b@`} {
		if _, err := executeExecSession(ctx, m, elicit, map[string]any{"session_id": id, "input": input, "wait": 0}); err != nil {
			t.Fatalf("safe setup/partial input %q failed: %v", input, err)
		}
	}
	if confirmCalls != 0 {
		t.Fatalf("setup or partial expansion prompted early (%d calls)", confirmCalls)
	}

	if _, err := executeExecSession(ctx, m, elicit, map[string]any{"session_id": id, "input": "P}\n"}); err == nil || !strings.Contains(err.Error(), "denied") {
		t.Fatalf("split @P expansion was not denied: %v", err)
	}
	if confirmCalls != 1 || !strings.Contains(approvalMessage, `echo ${b@P}`) {
		t.Fatalf("prompt transformation approval = %q (%d calls)", approvalMessage, confirmCalls)
	}
}

func TestTerminalInputControlsFailClosedUntilLineSubmission(t *testing.T) {
	if !hasImmediateTerminalControl("\t") {
		t.Fatal("Tab can invoke programmable completion and must require approval")
	}
	if hasImmediateTerminalControl("\n\b\x7f\x15") {
		t.Fatal("modelled line-editing controls must not require approval by themselves")
	}
	if !terminalInputUncertainAfter(false, "ec\t") {
		t.Fatal("completion left terminal input classified as known")
	}
	if terminalInputUncertainAfter(true, "\n") {
		t.Fatal("line submission did not restore a known input boundary")
	}
	if !terminalInputUncertainAfter(false, "\n\t") {
		t.Fatal("control after the final line boundary did not make input uncertain")
	}
}

func TestTerminalControlApprovalsAreNeverRemembered(t *testing.T) {
	calls := 0
	elicit := &tool.Elicitation{Confirm: func(context.Context, string) (bool, error) {
		calls++
		return true, nil
	}}
	s := &execSession{stdin: &testWriteCloser{}}
	m := NewExecManager(nil)
	defer m.Close()

	for range 3 {
		if _, err := writeSessionInput(context.Background(), m, 1, s, elicit, "\t"); err != nil {
			t.Fatal(err)
		}
	}
	if calls != 3 {
		t.Fatalf("control approval called %d times, want one prompt per stateful key", calls)
	}
}

type testWriteCloser struct{ bytes.Buffer }

func (*testWriteCloser) Close() error { return nil }

func TestExecSessionCtrlCInterruptsPipeSession(t *testing.T) {
	m := NewExecManager(nil)
	defer m.Close()

	ctx := context.Background()

	out, err := executeExecCommand(ctx, m, t.TempDir(), nil, nil, map[string]any{
		"command": "sleep 30",
		"wait":    1,
	})
	if err != nil {
		t.Fatal(err)
	}
	id := sessionID(t, out)
	if !strings.Contains(out.Content.Text(), fmt.Sprintf("session_id %d", id)) {
		t.Fatalf("output = %q", out.Content.Text())
	}

	out, err = executeExecSession(ctx, m, nil, map[string]any{"session_id": id, "input": "\u0003", "wait": 10})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out.Content.Text(), "signal: interrupt") {
		t.Fatalf("output = %q", out.Content.Text())
	}
}

func TestExecSessionPollReportsExitedProcessWithZeroWait(t *testing.T) {
	// With wait=0 the timer and the exit channel are both ready; the poll must
	// still report the exit rather than racing into "still running".
	for range 50 {
		m := NewExecManager(nil)

		out, err := executeExecCommand(t.Context(), m, t.TempDir(), nil, nil, map[string]any{"command": "echo hi", "wait": 0})
		if err != nil {
			m.Close()
			t.Fatal(err)
		}
		if s := m.get(sessionID(t, out)); s != nil {
			<-s.done
			out, err = executeExecSession(t.Context(), m, nil, map[string]any{"session_id": s.id, "wait": 0})
			if err != nil {
				m.Close()
				t.Fatal(err)
			}
		}
		m.Close()

		if !strings.Contains(out.Content.Text(), "Command completed") || strings.Contains(out.Content.Text(), "still running") {
			t.Fatalf("exited process reported as running: %q", out.Content.Text())
		}
	}
}

func TestExecCommandZeroWaitReturnsExitedProcessInline(t *testing.T) {
	for range 50 {
		m := NewExecManager(nil)
		out, err := executeExecCommand(t.Context(), m, t.TempDir(), nil, nil, map[string]any{"command": "true", "wait": 0})
		m.Close()
		if err != nil {
			t.Fatal(err)
		}
		// Either the process had not exited yet (a session is handed back) or it
		// had, in which case the result must be the completed one.
		if !strings.Contains(out.Content.Text(), "Command completed") && !strings.Contains(out.Content.Text(), fmt.Sprintf("session_id %d", sessionID(t, out))) {
			t.Fatalf("unexpected result: %q", out.Content.Text())
		}
	}
}

func TestExecSessionBufferCap(t *testing.T) {
	s := &execSession{done: make(chan struct{})}

	s.Write(bytes.Repeat([]byte("a"), maxUnreadBytes+1000))

	out := s.drain()
	if !strings.Contains(out, "1000 bytes of earlier output dropped") {
		t.Fatalf("missing drop marker: %q", out[:80])
	}
	if len(out) > maxUnreadBytes+100 {
		t.Fatalf("drained %d bytes", len(out))
	}

	if s.drain() != "" {
		t.Fatal("expected empty buffer after drain")
	}
}

func TestExecRecreatesRemovedPrivateTempForSubsequentWorkdir(t *testing.T) {
	m := NewExecManager(nil)
	defer m.Close()
	workspace := t.TempDir()
	privateTemp := filepath.Join(t.TempDir(), "private-temp")
	opts := &Options{TempDir: privateTemp, DisableSandbox: true}
	allow := &tool.Elicitation{Confirm: func(context.Context, string) (bool, error) { return true, nil }}

	if res, err := executeExecCommand(t.Context(), m, workspace, allow, opts, map[string]any{"command": `rmdir "$TMPDIR"`, "wait": 10}); err != nil || res.IsError {
		t.Fatalf("remove private temp: %v %s", err, res.Content.Text())
	}
	if info, err := os.Stat(privateTemp); err != nil || !info.IsDir() {
		t.Fatalf("private temp not restored on exit: %v", err)
	}
	_ = os.RemoveAll(privateTemp)
	res, err := executeExecCommand(t.Context(), m, workspace, nil, opts, map[string]any{"command": "pwd", "workdir": privateTemp, "wait": 10})
	if err != nil || res.IsError || !strings.Contains(res.Content.Text(), privateTemp) {
		t.Fatalf("subsequent workdir in private temp: %v %s", err, res.Content.Text())
	}
}

// Escalated runs keep the session's private temp, so staged files stay reachable.
func TestExecEscalationKeepsPrivateTemp(t *testing.T) {
	t.Setenv(workspaceSandboxActiveEnv, "")
	privateTemp := filepath.Join(t.TempDir(), "private")
	if err := os.Mkdir(privateTemp, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(privateTemp, "staged"), []byte("staged"), 0o600); err != nil {
		t.Fatal(err)
	}
	elicit := &tool.Elicitation{Review: func(context.Context, tool.Approval) (tool.Verdict, error) {
		return tool.Verdict{Allowed: true}, nil
	}}
	m := NewExecManager(nil)
	defer m.Close()
	result, err := executeExecCommand(t.Context(), m, t.TempDir(), elicit, &Options{TempDir: privateTemp}, map[string]any{
		"command": `cat "$TMPDIR/staged"`, "wait": 10,
		"sandbox_permissions": "require_escalated", "justification": "read a staged file",
	})
	if err != nil || result.IsError || !strings.Contains(result.Content.Text(), "staged") {
		t.Fatalf("escalated run lost private temp: %+v, %v", result, err)
	}
}

func TestExecSessionIDsDoNotRepeatAcrossManagers(t *testing.T) {
	restored, current := NewExecManager(nil), NewExecManager(nil)
	defer restored.Close()
	defer current.Close()
	start := func(m *ExecManager) int {
		out, err := executeExecCommand(t.Context(), m, t.TempDir(), nil, nil, map[string]any{"command": "sleep 30", "wait": 0})
		if err != nil {
			t.Fatal(err)
		}
		return sessionID(t, out)
	}
	stale, fresh := start(restored), start(current)
	if stale == fresh || stale > 999_999 || fresh > 999_999 {
		t.Fatalf("session IDs %d and %d", stale, fresh)
	}
	if _, err := executeExecSession(t.Context(), current, nil, map[string]any{"session_id": stale, "kill": true}); err == nil {
		t.Fatal("an ID from another manager reached its process")
	}
}
