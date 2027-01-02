package shell

import (
	"context"
	"fmt"
	"io"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/adrianliechti/wingman-agent/pkg/vfs"
)

type exitStatus int

func (e exitStatus) Error() string { return fmt.Sprintf("exit status %d", int(e)) }
func (e exitStatus) ExitCode() int { return int(e) }

// scriptedInterpreter knows a few commands, and nothing of this computer.
type scriptedInterpreter struct {
	files *vfs.Memory
	last  Script
}

func (*scriptedInterpreter) Describe() string      { return "A shell made for a test." }
func (in *scriptedInterpreter) System() vfs.System { return in.files }

func (in *scriptedInterpreter) Run(ctx context.Context, script Script) error {
	in.last = script
	switch script.Command {
	case "wait":
		<-ctx.Done()
		return ctx.Err()
	case "fail":
		_, _ = io.WriteString(script.Stderr, "no such thing\n")
		return exitStatus(3)
	default:
		_, _ = fmt.Fprintf(script.Stdout, "ran %s in %s\n", script.Command, script.Dir)
		return nil
	}
}

func interpreted(t *testing.T) (*scriptedInterpreter, *ExecManager, *Options) {
	t.Helper()
	in := &scriptedInterpreter{files: vfs.NewMemory()}
	if err := vfs.MkdirAll(in.files, "/workspace/sub", 0o755); err != nil {
		t.Fatal(err)
	}
	m := NewExecManager(nil)
	t.Cleanup(m.Close)
	return in, m, &Options{Interpreter: in}
}

func TestExecRunsCommandsWithInterpreter(t *testing.T) {
	t.Setenv("SECRET_OF_THE_HOST", "1")
	in, m, opts := interpreted(t)
	tools := ExecTools(m, "/workspace", nil, opts)
	execTool := tools[0]
	if !strings.Contains(execTool.Description, in.Describe()) {
		t.Error("the model is not told which shell it has")
	}
	if _, ok := execTool.Parameters["properties"].(map[string]any)["tty"]; ok {
		t.Error("a terminal is offered")
	}
	for _, key := range []string{"input", "eof"} {
		if _, ok := tools[1].Parameters["properties"].(map[string]any)[key]; ok {
			t.Errorf("session offers unsupported %q", key)
		}
	}
	if _, err := ToolCommand(t.Context(), "build", "/workspace", "/workspace", opts); err == nil {
		t.Fatal("built a native command for an interpreter")
	}
	for _, args := range []map[string]any{
		{"command": "build", "tty": true},
		{"command": "build", "sandbox_permissions": "require_escalated", "justification": "test"},
	} {
		if _, err := execTool.Execute(t.Context(), args); err == nil || in.last.Command != "" {
			t.Fatalf("accepted unsupported request %v: %v", args, err)
		}
	}

	result, err := execTool.Execute(t.Context(), map[string]any{"command": "build", "workdir": "sub"})
	if err != nil {
		t.Fatal(err)
	}
	if text := result.Content.Text(); !strings.Contains(text, "ran build in "+filepath.FromSlash("/workspace/sub")) || result.IsError {
		t.Errorf("result = %q, error %v", text, result.IsError)
	}
	if slices.ContainsFunc(in.last.Env, func(v string) bool { return strings.HasPrefix(v, "SECRET_OF_THE_HOST=") }) {
		t.Error("the command sees a variable of this process")
	}

	result, err = execTool.Execute(t.Context(), map[string]any{"command": "fail"})
	if err != nil {
		t.Fatal(err)
	}
	if text := result.Content.Text(); !strings.Contains(text, "no such thing") || result.Metadata["exit_code"] != 3 {
		t.Errorf("result = %q, metadata %v", text, result.Metadata)
	}
}

func TestInterpretedSessionRefusesInputAndCanBeKilled(t *testing.T) {
	_, m, opts := interpreted(t)
	started, err := executeExecCommand(t.Context(), m, "/workspace", nil, opts, map[string]any{"command": "wait", "wait": 0})
	if err != nil {
		t.Fatal(err)
	}
	id := started.Metadata["session_id"]
	if _, err := executeExecSession(t.Context(), m, nil, map[string]any{"session_id": id, "input": "yes\n"}); err == nil || !strings.Contains(err.Error(), "no input here") {
		t.Errorf("input: %v", err)
	}
	killed, err := executeExecSession(t.Context(), m, nil, map[string]any{"session_id": id, "kill": true})
	if err != nil {
		t.Fatal(err)
	}
	if text := killed.Content.Text(); !strings.Contains(text, "killed") {
		t.Errorf("result = %q", text)
	}
}
