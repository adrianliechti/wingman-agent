package external

import (
	"context"
	"errors"
	"io"
	"slices"
	"strings"
	"testing"

	"github.com/adrianliechti/wingman-agent/pkg/harness/tool"
	"github.com/adrianliechti/wingman-agent/pkg/harness/tool/shell"
	"github.com/adrianliechti/wingman-agent/pkg/vfs"
)

type exitStatus int

func (exitStatus) Error() string   { return "failed" }
func (e exitStatus) ExitCode() int { return int(e) }

type recordingInterpreter struct {
	files *vfs.Memory
	last  shell.Script
	err   error
}

func (*recordingInterpreter) Describe() string      { return "" }
func (in *recordingInterpreter) System() vfs.System { return in.files }

func (in *recordingInterpreter) Run(_ context.Context, script shell.Script) error {
	in.last = script
	_, _ = io.WriteString(script.Stderr, "not here")
	return in.err
}

func TestCommandHookUsesInterpreter(t *testing.T) {
	t.Setenv("SECRET_OF_THE_HOST", "1")
	// It would exit with 0 as a program.
	cfg := configFor("PreToolUse", "", Handler{Type: "command", Command: "exit 0 # ${PLUGIN_ROOT}", CommandWindows: "exit 0"})
	for _, test := range []struct {
		err   error
		block bool
	}{{exitStatus(2), true}, {exitStatus(1), false}, {errors.New("no shell"), false}, {nil, false}} {
		in := &recordingInterpreter{files: vfs.NewMemory(), err: test.err}
		hooks := cfg.BuildWithOptions("/workspace", BuildOptions{Interpreter: in, Environment: map[string]string{"PLUGIN_ROOT": "/plugin"}})
		outcome, err := hooks.PreToolUse[0](t.Context(), tool.ToolCall{Name: "shell"})
		if err != nil || outcome.Block != test.block || test.block && outcome.Reason != "not here" {
			t.Errorf("%v: outcome = %+v, %v", test.err, outcome, err)
		}
		if in.last.Command != "exit 0 # /plugin" || in.last.Dir != "/workspace" || !slices.Equal(in.last.Env, []string{"PLUGIN_ROOT=/plugin"}) {
			t.Errorf("script = %+v", in.last)
		}
		if !strings.Contains(string(in.last.Input), `"hook_event_name":"PreToolUse"`) {
			t.Errorf("input = %s", in.last.Input)
		}
	}
}

func TestCommandHookRequiresMatchingFilesystem(t *testing.T) {
	in := &recordingInterpreter{files: vfs.NewMemory()}
	for _, options := range []BuildOptions{
		{System: vfs.NewMemory()},
		{System: vfs.NewMemory(), Interpreter: in},
		{System: vfs.Host, Interpreter: in},
	} {
		result := Handler{Command: "exit 0"}.runCommand(t.Context(), "/workspace", nil, options)
		if result.err == nil || result.exitCode != -1 || in.last.Command != "" {
			t.Fatalf("unexpected execution for %+v: %+v", options, result)
		}
	}
}
