package server

import (
	"context"
	"errors"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/adrianliechti/wingman-agent/pkg/acp"
	"github.com/adrianliechti/wingman-agent/pkg/code"
	"github.com/adrianliechti/wingman-agent/pkg/code/agent"
	"github.com/adrianliechti/wingman-agent/pkg/harness/tool/shell"
	"github.com/adrianliechti/wingman-agent/pkg/vfs"
)

type memoryShell struct{ *vfs.Memory }

func (m memoryShell) System() vfs.System                    { return m.Memory }
func (memoryShell) Describe() string                        { return "in-memory test shell" }
func (memoryShell) Run(context.Context, shell.Script) error { return errors.New("unexpected command") }

type missingFilesystem struct{ memoryShell }

func (missingFilesystem) System() vfs.System { return nil }

func TestACPRejectsMissingInterpreterFilesystem(t *testing.T) {
	var cfg agent.Config
	cfg.Interpreter = missingFilesystem{}
	err := RunWithConfig(t.Context(), cfg, strings.NewReader(""), io.Discard)
	if err == nil || !strings.Contains(err.Error(), "filesystem") {
		t.Fatalf("RunWithConfig() = %v, want missing filesystem error", err)
	}
}

func TestACPSessionsFollowInterpreterFilesystem(t *testing.T) {
	ctx := t.Context()
	s := newContractServer(t).(*contractServer)
	t.Cleanup(func() { _ = s.Close() })
	cwd := filepath.Join(t.TempDir(), "virtual-project")
	files := vfs.NewMemory()
	if err := vfs.MkdirAll(files, cwd, 0755); err != nil {
		t.Fatal(err)
	}
	s.config.Interpreter = memoryShell{files}
	created, err := s.NewSession(ctx, acp.NewSessionRequest{Cwd: cwd})
	if err != nil {
		t.Fatal(err)
	}
	id := created.SessionId
	entry := s.lookupSession(id)
	if entry.workspace.ws.System() != files {
		t.Fatal("ACP opened the wrong filesystem")
	}
	if err := entry.agent.RecordUserShellCommand(string(id), "echo saved", "saved", 0, 0); err != nil {
		t.Fatal(err)
	}
	if err := entry.agent.Save(string(id)); err != nil {
		t.Fatal(err)
	}
	closeSession := func(id acp.SessionId) {
		t.Helper()
		if _, err := s.CloseSession(ctx, acp.CloseSessionRequest{SessionId: id}); err != nil {
			t.Fatal(err)
		}
	}
	closeSession(id)

	list := func(want int) {
		t.Helper()
		listed, err := s.ListSessions(ctx, acp.ListSessionsRequest{Cwd: &cwd})
		if err != nil || len(listed.Sessions) != want {
			t.Fatalf("listed sessions = %+v, %v, want %d", listed, err, want)
		}
	}
	list(1)
	if _, err := s.ResumeSession(ctx, acp.ResumeSessionRequest{Cwd: cwd, SessionId: id}); err != nil {
		t.Fatal(err)
	}
	if len(s.lookupSession(id).agent.Messages(string(id))) == 0 {
		t.Fatal("resumed history is empty")
	}
	fork, err := s.ForkSession(ctx, acp.ForkSessionRequest{Cwd: cwd, SessionId: id})
	if err != nil {
		t.Fatal(err)
	}
	list(2)
	closeSession(id)
	closeSession(fork.SessionId)
	// An ACP client can delete an unloaded session after listing it.
	for _, sid := range []acp.SessionId{id, fork.SessionId} {
		if _, err := s.DeleteSession(ctx, acp.DeleteSessionRequest{SessionId: sid}); err != nil {
			t.Fatal(err)
		}
	}
	list(0)
	for _, path := range []string{cwd, code.SessionsDir(cwd)} {
		if _, err := os.Stat(path); !errors.Is(err, fs.ErrNotExist) {
			t.Fatalf("host path %s was accessed: %v", path, err)
		}
	}
}
