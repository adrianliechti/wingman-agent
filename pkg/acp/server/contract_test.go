package server

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/adrianliechti/wingman-agent/internal/testenv"
	"github.com/adrianliechti/wingman-agent/pkg/acp"
	"github.com/adrianliechti/wingman-agent/pkg/acp/internal/acptest"
	"github.com/adrianliechti/wingman-agent/pkg/code/agent"
)

func TestACPContract(t *testing.T) {
	acptest.Run(t, newContractServer)
}

// cancelOnProgressConnection is a client that cancels the turn while it is
// being told about the turn's first output.
type cancelOnProgressConnection struct {
	acptest.NoElicitation
	cancel func()
	called atomic.Bool
}

func (c *cancelOnProgressConnection) Done() <-chan struct{} { return nil }

func (c *cancelOnProgressConnection) SessionUpdate(_ context.Context, n acp.SessionNotification) error {
	chunk := n.Update.AgentMessageChunk
	if chunk != nil && chunk.Content.Text != nil && strings.Contains(chunk.Content.Text.Text, acptest.CancelText) && c.called.CompareAndSwap(false, true) {
		c.cancel()
	}
	return nil
}

func (c *cancelOnProgressConnection) RequestPermission(context.Context, acp.RequestPermissionRequest) (acp.RequestPermissionResponse, error) {
	return acp.RequestPermissionResponse{Outcome: acp.NewRequestPermissionOutcomeCancelled()}, nil
}

func TestPromptCancellationDuringNotification(t *testing.T) {
	s := newContractServer(t).(*contractServer)
	t.Cleanup(func() { _ = s.Close() })
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	client := &cancelOnProgressConnection{cancel: cancel}
	s.SetClientConnection(client)
	session, err := s.NewSession(ctx, acp.NewSessionRequest{Cwd: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}

	result, err := s.Prompt(ctx, acp.PromptRequest{SessionId: session.SessionId, Prompt: []acp.ContentBlock{acp.TextBlock(acptest.CancelPrompt)}})
	if !client.called.Load() || err != nil || result.StopReason != acp.StopReasonCancelled {
		t.Fatalf("cancelled=%t result=%+v error=%v", client.called.Load(), result, err)
	}
}

type contractServer struct {
	*Server
	model *httptest.Server
}

func newContractServer(t *testing.T) acptest.Agent {
	t.Helper()
	testenv.UserHome(t)
	testenv.WingmanHome(t)
	unsetEnv(t, "WINGMAN_URL")
	unsetEnv(t, "WINGMAN_TOKEN")
	unsetEnv(t, "WINGMAN_MODEL")
	t.Setenv("OPENAI_API_KEY", "contract-key")
	t.Setenv("OPENAI_DEFAULT_MODEL", "contract-model")

	backend := &contractModelBackend{}
	model := httptest.NewServer(backend)
	t.Setenv("OPENAI_BASE_URL", model.URL)

	cfg, err := agent.DefaultConfig()
	if err != nil {
		model.Close()
		t.Fatal(err)
	}
	return &contractServer{
		Server: &Server{
			config:      cfg,
			sessions:    map[acp.SessionId]*sessionEntry{},
			sessionDirs: map[acp.SessionId]string{},
			workspaces:  map[string]*workspaceEntry{},
		},
		model: model,
	}
}

func (s *contractServer) Close() error {
	s.close()
	s.model.Close()
	return nil
}

type contractModelBackend struct {
	mu          sync.Mutex
	normalCalls int
}

func (b *contractModelBackend) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	switch r.URL.Path {
	case "/models":
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{"object":"list","data":[{"id":"contract-model","object":"model","created":0,"owned_by":"contract"}]}`)
	case "/responses":
		body, _ := io.ReadAll(r.Body)
		w.Header().Set("Content-Type", "text/event-stream")
		if strings.Contains(string(body), acptest.CancelPrompt) && !strings.Contains(string(body), acptest.NormalPrompt) {
			writeContractSSE(w, map[string]any{
				"type": "response.output_text.delta", "sequence_number": 1,
				"item_id": "cancel-message", "output_index": 0, "content_index": 0,
				"delta": acptest.CancelText,
			})
			if f, ok := w.(http.Flusher); ok {
				f.Flush()
			}
			<-r.Context().Done()
			return
		}

		b.mu.Lock()
		b.normalCalls++
		call := b.normalCalls
		b.mu.Unlock()
		if call == 1 {
			writeContractSSE(w, map[string]any{
				"type": "response.output_item.done", "sequence_number": 1, "output_index": 0,
				"item": map[string]any{
					"type": "function_call", "id": "contract-function", "call_id": "contract-tool",
					"name": "glob", "arguments": `{"pattern":"*"}`, "status": "completed",
				},
			})
			writeContractSSE(w, completedEvent(2, 11, 2, 0, 3, 0, nil))
			return
		}
		writeContractSSE(w, map[string]any{
			"type": "response.output_text.delta", "sequence_number": 1,
			"item_id": "contract-message", "output_index": 0, "content_index": 0,
			"delta": acptest.NormalText,
		})
		final := streamingTextItem(acptest.NormalText)
		final["id"] = "contract-message"
		final["phase"] = "final_answer"
		writeContractSSE(w, completedEvent(2, 13, 4, 0, 5, 0, []map[string]any{final}))
	default:
		http.NotFound(w, r)
	}
}

func writeContractSSE(w io.Writer, event map[string]any) {
	data, _ := json.Marshal(event)
	_, _ = w.Write(append(append([]byte("data: "), data...), '\n', '\n'))
}

func TestACPV2Contract(t *testing.T) { acptest.RunV2(t, newContractServer) }

func TestACPTCK(t *testing.T) { acptest.ServeTCK(t, newContractServer) }
