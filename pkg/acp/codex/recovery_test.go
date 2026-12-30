package codex

import (
	"encoding/json"
	"strings"
	"sync"
	"testing"

	"github.com/adrianliechti/wingman-agent/pkg/acp"
)

// savedThread serves one saved thread and records the requests for it.
type savedThread struct {
	mu       sync.Mutex
	requests map[string][]json.RawMessage
	reply    map[string]any
	provider string
}

func (f *savedThread) handle(s *contractAppServer, req rpcMessage) {
	f.mu.Lock()
	f.requests[req.Method] = append(f.requests[req.Method], req.Params)
	f.mu.Unlock()
	switch req.Method {
	case "config/read":
		s.respond(req, map[string]any{"config": map[string]any{"model_provider": "wingman"}})
	case "thread/read":
		s.respond(req, map[string]any{"thread": map[string]any{"id": "saved", "modelProvider": f.provider}})
	case "thread/resume":
		s.respond(req, f.reply)
	default:
		s.respond(req, map[string]any{})
	}
}

func (f *savedThread) last(method string) string {
	f.mu.Lock()
	defer f.mu.Unlock()
	if n := len(f.requests[method]); n > 0 {
		return string(f.requests[method][n-1])
	}
	return ""
}

func resumeSaved(t *testing.T, f *savedThread, extra string) (*Agent, *protocolPeer, rpcMessage) {
	t.Helper()
	f.requests = map[string][]json.RawMessage{}
	agent, _ := scriptedAgent(t, f.handle)
	peer := newProtocolPeer(t, agent)
	peer.initialize(t, `{}`)
	peer.send(t, `"resume"`, "session/resume", `{"sessionId":"saved","cwd":`+contractCwdJSON+`,"mcpServers":[]`+extra+`}`)
	return agent, peer, peer.response(t, `"resume"`)
}

func TestResumeKeepsTheSavedMode(t *testing.T) {
	for _, tt := range []struct{ sandbox, approval, want string }{
		{"readOnly", "on-request", "plan"},
		{"workspaceWrite", "on-request", "agent"},
		{"dangerFullAccess", "never", "unattended"},
		{"dangerFullAccess", "on-request", "agent"},
	} {
		t.Run(tt.sandbox+" "+tt.approval, func(t *testing.T) {
			f := &savedThread{provider: "wingman", reply: map[string]any{
				"thread": map[string]any{"id": "saved"}, "model": "m",
				"approvalPolicy": tt.approval, "sandbox": map[string]any{"type": tt.sandbox},
			}}
			agent, _, frame := resumeSaved(t, f, `,"additionalDirectories":[`+contractCwdJSON+`]`)
			if frame.Error != nil {
				t.Fatalf("resume: %+v", frame.Error)
			}
			if got := agent.lookup("saved").mode; got != tt.want {
				t.Errorf("mode = %q, want %q", got, tt.want)
			}
			// Either makes Codex replace what the thread has saved.
			if sent := f.last("thread/resume"); strings.Contains(sent, "sandbox_workspace_write") || strings.Contains(sent, "modelProvider") {
				t.Errorf("thread/resume overrides the saved settings: %s", sent)
			}
		})
	}
}

func TestResumeMovesAThreadToTheConfiguredProvider(t *testing.T) {
	f := &savedThread{provider: "openai", reply: map[string]any{"thread": map[string]any{"id": "saved"}, "model": "m"}}
	if _, _, frame := resumeSaved(t, f, ""); frame.Error != nil {
		t.Fatalf("resume: %+v", frame.Error)
	}
	if sent := f.last("thread/resume"); !strings.Contains(sent, `"modelProvider":"wingman"`) {
		t.Errorf("thread/resume = %s", sent)
	}
}

func TestAModeIsSavedWithTheThread(t *testing.T) {
	f := &savedThread{provider: "wingman", reply: map[string]any{"thread": map[string]any{"id": "saved"}, "model": "m"}}
	agent, _, frame := resumeSaved(t, f, "")
	if frame.Error != nil {
		t.Fatalf("resume: %+v", frame.Error)
	}
	if _, err := agent.SetSessionConfigOption(t.Context(), acp.SetSessionConfigOptionRequest{ValueId: &acp.SetSessionConfigOptionValueId{
		SessionId: "saved", ConfigId: acp.ModeConfigID, Value: "plan",
	}}); err != nil {
		t.Fatal(err)
	}
	if sent := f.last("thread/settings/update"); !strings.Contains(sent, `"readOnly"`) || strings.Contains(sent, "collaborationMode") {
		t.Errorf("thread/settings/update = %s", sent)
	}
}

func TestOutputBeforeStreamingIsKept(t *testing.T) {
	var out strings.Builder
	d := newEventDispatcher(t.Context(), newFrameConn(&out), "s")
	d.handle("item/started", json.RawMessage(`{"item":{"id":"c","type":"commandExecution","command":"x","status":"inProgress"}}`))
	d.handle("item/commandExecution/outputDelta", json.RawMessage(`{"itemId":"c","delta":"late"}`))
	d.handle("item/completed", json.RawMessage(`{"item":{"id":"c","type":"commandExecution","status":"completed","aggregatedOutput":"early late"}}`))
	if !strings.Contains(out.String(), "early late") {
		t.Errorf("updates = %s", out.String())
	}
}
