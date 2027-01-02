package server

import (
	"context"
	"encoding/json"
	"errors"
	"net"
	"os"
	"slices"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"github.com/adrianliechti/wingman-agent/pkg/acp"
	"github.com/adrianliechti/wingman-agent/pkg/acp/internal/acptest"
	"github.com/adrianliechti/wingman-agent/pkg/code"
	"github.com/adrianliechti/wingman-agent/pkg/code/agent"
	"github.com/adrianliechti/wingman-agent/pkg/harness"
	"github.com/adrianliechti/wingman-agent/pkg/harness/tool"
	"github.com/adrianliechti/wingman-agent/pkg/session"
)

type scopedFormClient struct {
	recordingClient
	entered chan scopedFormCall
	release map[string]chan struct{}
}

type scopedFormCall struct {
	sid string
	ctx context.Context
}

func (c *scopedFormClient) CreateElicitation(ctx context.Context, req acp.CreateElicitationRequest) (acp.CreateElicitationResponse, error) {
	sid := string(req.Form.Session.SessionId)
	c.entered <- scopedFormCall{sid, ctx}
	if release := c.release[sid]; release != nil {
		<-release
	}
	return acp.CreateElicitationResponse{Accept: &acp.CreateElicitationAccept{Content: acptest.Answers(map[string]any{"ok": true})}}, nil
}

func TestConcurrentFormsPreserveSessionScopeAndCancellation(t *testing.T) {
	t.Setenv("WINGMAN_ELICITATION", "")
	synctest.Test(t, func(t *testing.T) {
		serverIO, clientIO := net.Pipe()
		defer serverIO.Close()
		defer clientIO.Close()
		s := &Server{}
		s.formElicitation.Store(true)
		acp.NewAgentConnection(s, serverIO, serverIO)
		client := &scopedFormClient{entered: make(chan scopedFormCall, 2), release: map[string]chan struct{}{"a": make(chan struct{}), "b": make(chan struct{})}}
		_ = acp.NewClientSideConnection(client, clientIO, clientIO)
		ctx, cancel := context.WithCancel(code.WithSessionID(context.Background(), "a"))
		defer cancel()
		first, second := make(chan tool.ElicitResult, 1), make(chan tool.ElicitResult, 1)
		req := tool.ElicitRequest{Message: "Continue?", Fields: []tool.ElicitField{{Name: "ok", Type: "boolean"}}}
		go func() { r, _ := s.Elicit(ctx, req); first <- r }()
		go func() { r, _ := s.Elicit(code.WithSessionID(context.Background(), "b"), req); second <- r }()
		calls := map[string]context.Context{}
		for range 2 {
			call := <-client.entered
			calls[call.sid] = call.ctx
		}
		if calls["a"] == nil || calls["b"] == nil {
			t.Fatalf("form session scope = %#v", calls)
		}
		cancel()
		if r := <-first; r.Action != tool.ElicitCancel {
			t.Fatalf("cancelled form = %#v", r)
		}
		synctest.Wait()
		if calls["b"].Err() != nil {
			t.Fatal("cancellation affected the other session")
		}
		close(client.release["a"])
		close(client.release["b"])
		if r := <-second; r.Action != tool.ElicitAccept {
			t.Fatalf("other form = %#v", r)
		}
	})
}

func TestConcurrentClosePreservesRetainedWorkspaceUntilPromptEnds(t *testing.T) {
	const id = acp.SessionId("session")
	// One independent reference keeps the zero-resource workspace usable here.
	w := &workspaceEntry{refs: 2, key: "workspace"}
	s := &Server{sessions: map[acp.SessionId]*sessionEntry{id: {id: id, workspace: w}}}
	s.workspaceRefs.Add(w.refs)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	_, finish, err := s.retainSession(ctx, id, cancel)
	if err != nil {
		t.Fatal(err)
	}
	var wg sync.WaitGroup
	for range 32 {
		wg.Go(func() { _, _ = s.CloseSession(context.Background(), acp.CloseSessionRequest{SessionId: id}) })
	}
	wg.Wait()
	if ctx.Err() == nil {
		t.Fatal("close did not cancel the active prompt")
	}
	if w.refs != 2 {
		t.Fatalf("workspace prematurely released: refs=%d", w.refs)
	}
	if _, _, err := s.retainSession(context.Background(), id, func() {}); err == nil {
		t.Fatal("closing session accepted another prompt")
	}
	finish()
	s.releaseWorkspace(w)
	if w.refs != 1 || s.lookupSession(id) != nil {
		t.Fatal("prompt cleanup leaked a session or workspace reference")
	}
}

func TestCancelledPromptCannotAcquireIdleSession(t *testing.T) {
	w := &workspaceEntry{refs: 1}
	s := &Server{sessions: map[acp.SessionId]*sessionEntry{"s": {workspace: w}}}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, _, err := s.retainSession(ctx, "s", func() {}); !errors.Is(err, context.Canceled) {
		t.Fatalf("cancelled prompt = %v", err)
	}
	if w.refs != 1 || s.sessions["s"].cancel != nil {
		t.Fatal("cancelled prompt changed session ownership")
	}
}

func TestCloseWaitsForPromptWorkspaceRelease(t *testing.T) {
	s := newContractServer(t).(*contractServer)
	t.Cleanup(func() { _ = s.Close() })
	response, err := s.NewSession(t.Context(), acp.NewSessionRequest{Cwd: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	sess, finish, err := s.retainSession(ctx, response.SessionId, cancel)
	if err != nil {
		t.Fatal(err)
	}
	done := make(chan struct{})
	go func() { s.close(); close(done) }()
	<-ctx.Done()
	select {
	case <-done:
		t.Error("shutdown returned while a prompt still retained its workspace")
	case <-time.After(20 * time.Millisecond):
	}
	if _, err := sess.workspace.ws.Files.Stat("."); err != nil {
		t.Errorf("shutdown closed a retained workspace: %v", err)
	}
	finish()
	s.releaseWorkspace(sess.workspace)
	<-done
	if _, err := sess.workspace.ws.Files.Stat("."); !errors.Is(err, os.ErrClosed) {
		t.Errorf("shutdown left the workspace open: %v", err)
	}
}

func TestClosingServerRejectsPromptAdmission(t *testing.T) {
	w := &workspaceEntry{refs: 1}
	s := &Server{closing: true, sessions: map[acp.SessionId]*sessionEntry{"s": {workspace: w}}}
	if _, _, err := s.retainSession(t.Context(), "s", func() {}); err == nil {
		t.Fatal("closing server accepted a prompt")
	}
	if w.refs != 1 || s.sessions["s"].cancel != nil {
		t.Fatal("rejected prompt changed session ownership")
	}
}

func TestClosingServerRejectsLateSessionRegistration(t *testing.T) {
	s := &Server{closing: true, sessions: map[acp.SessionId]*sessionEntry{}}
	w := &workspaceEntry{agent: &agent.Agent{}, refs: 1}
	if err := s.registerSession("new", w); err == nil {
		t.Fatal("registered session after shutdown")
	}
	if err := s.replaceLoadedSession("old", w); err == nil {
		t.Fatal("attached loaded session after shutdown")
	}
	if len(s.sessions) != 0 || w.refs != 1 {
		t.Fatal("rejected registration changed ownership")
	}
}

// resumeRecorder reports how the server's own ResumeSession ended. A client
// that stopped reading cannot be asked.
type resumeRecorder struct {
	*contractServer
	resumed chan error
}

func (r *resumeRecorder) ResumeSession(ctx context.Context, params acp.ResumeSessionRequest) (acp.ResumeSessionResponse, error) {
	response, err := r.contractServer.ResumeSession(ctx, params)
	r.resumed <- err
	return response, err
}

func TestHistoryReplaySurfacesStalledClientWrite(t *testing.T) {
	s := &resumeRecorder{contractServer: newContractServer(t).(*contractServer), resumed: make(chan error, 1)}
	cwd := t.TempDir()
	const id = "stored-session"
	if err := session.Save(code.SessionsDir(cwd), id, harness.State{Messages: []harness.Message{
		{Role: harness.RoleUser, Content: []harness.Content{{Text: "question"}}},
		{Role: harness.RoleAssistant, Content: []harness.Content{{Text: "history"}}},
	}}); err != nil {
		t.Fatal(err)
	}

	local, peer := net.Pipe()
	writer := acp.NewConnectionWriter(local, 200*time.Millisecond)
	conn := acp.NewAgentConnection(s, writer, local)
	t.Cleanup(func() { _ = peer.Close(); _ = writer.Close(); <-conn.Done(); _ = s.Close() })
	_ = peer.SetDeadline(time.Now().Add(10 * time.Second))
	enc, dec := json.NewEncoder(peer), json.NewDecoder(peer)
	if err := enc.Encode(map[string]any{"jsonrpc": "2.0", "id": 1, "method": "initialize", "params": map[string]any{"protocolVersion": 2, "info": map[string]string{"name": "test", "version": "1"}}}); err != nil {
		t.Fatal(err)
	}
	var initialized struct{ Result json.RawMessage }
	if err := dec.Decode(&initialized); err != nil || initialized.Result == nil {
		t.Fatalf("initialize: %+v, err %v", initialized, err)
	}

	// The client asks for the history and then reads none of it.
	if err := enc.Encode(map[string]any{"jsonrpc": "2.0", "id": 2, "method": "session/resume", "params": map[string]any{"sessionId": id, "cwd": cwd, "replayFrom": map[string]string{"type": "start"}}}); err != nil {
		t.Fatal(err)
	}
	select {
	case err := <-s.resumed:
		if err == nil {
			t.Fatal("history replay reported success after a failed write")
		}
	case <-time.After(10 * time.Second):
		t.Fatal("history replay is stuck behind a client that does not read")
	}
	if writer.Err() == nil {
		t.Fatal("stalled transport remained open")
	}
}

func TestNewSessionIncludesAvailableCommands(t *testing.T) {
	s := newContractServer(t).(*contractServer)
	server, peer := net.Pipe()
	conn := acp.NewAgentConnection(s, server, server)
	t.Cleanup(func() { _ = peer.Close(); _ = server.Close(); <-conn.Done(); _ = s.Close() })
	_ = peer.SetDeadline(time.Now().Add(5 * time.Second))
	enc, dec := json.NewEncoder(peer), json.NewDecoder(peer)
	call := func(id int, method string, params any) map[string]json.RawMessage {
		t.Helper()
		if err := enc.Encode(map[string]any{"jsonrpc": "2.0", "id": id, "method": method, "params": params}); err != nil {
			t.Fatal(err)
		}
		var frame struct {
			ID     int
			Result map[string]json.RawMessage
		}
		if err := dec.Decode(&frame); err != nil || frame.ID != id || frame.Result == nil {
			t.Fatalf("%s response out of order: %+v, err %v", method, frame, err)
		}
		return frame.Result
	}
	call(1, "initialize", map[string]any{"protocolVersion": 2, "info": map[string]string{"name": "test", "version": "1"}})
	result := call(2, "session/new", map[string]any{"cwd": t.TempDir(), "mcpServers": []any{}})
	var commands []acp.AvailableCommand
	if err := json.Unmarshal(result["availableCommands"], &commands); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"review", "init", "simplify", "skill-creator"} {
		if !slices.ContainsFunc(commands, func(command acp.AvailableCommand) bool { return command.Name == name }) {
			t.Errorf("missing skill %q in ACP commands %v", name, commands)
		}
	}
	if slices.ContainsFunc(commands, func(command acp.AvailableCommand) bool { return command.Name == "security-review" }) {
		t.Error("removed security-review skill still advertised")
	}
}
