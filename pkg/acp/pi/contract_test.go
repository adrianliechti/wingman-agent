package pi

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/adrianliechti/wingman-agent/pkg/acp"
	"github.com/adrianliechti/wingman-agent/pkg/acp/internal/acptest"
)

const (
	contractSessionID  = "00000000-0000-4000-8000-000000000003"
	contractToolCallID = "00000000-0000-4000-8000-000000000004"
	contractForkID     = "00000000-0000-4000-8000-000000000005"

	// contractSessionsEnv names the directory in which the helper keeps its
	// session files. Without it the helper keeps nothing.
	contractSessionsEnv = "PI_CONTRACT_SESSIONS"
)

func TestACPContract(t *testing.T) {
	acptest.Run(t, newStoredContractAgent)
}

func newContractAgent(t *testing.T) acptest.Agent {
	t.Helper()
	script, _, env := acptest.CommandHelper(t, "TestPiContractHelper", "PI_CONTRACT_HELPER")
	return New(Options{Path: script, Env: env})
}

// newStoredContractAgent has a sessions directory, as the adapter has when it
// runs Pi, so a session that was closed can be resumed, forked and deleted.
func newStoredContractAgent(t *testing.T) acptest.Agent {
	t.Helper()
	script, _, env := acptest.CommandHelper(t, "TestPiContractHelper", "PI_CONTRACT_HELPER")
	dir := t.TempDir()
	return New(Options{Path: script, Env: append(env, contractSessionsEnv+"="+dir), SessionsDir: dir})
}

// Forking and deleting need the session files. Without a sessions directory
// the agent neither advertises nor serves them.
func TestSessionsDirDecidesForkAndDelete(t *testing.T) {
	for name, tc := range map[string]struct {
		factory acptest.Factory
		stored  bool
	}{
		"without": {newContractAgent, false},
		"with":    {newStoredContractAgent, true},
	} {
		t.Run(name, func(t *testing.T) {
			agent := tc.factory(t).(*Agent)
			cc := acptest.Connect(t, agent, &recordingClient{})
			ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
			defer cancel()
			init, err := cc.Initialize(ctx, acp.InitializeRequest{Info: acp.Implementation{Name: "pi-test", Version: "1"}})
			if err != nil {
				t.Fatal(err)
			}
			caps := init.Capabilities.Session
			if (caps.Fork != nil) != tc.stored || (caps.Delete != nil) != tc.stored {
				t.Fatalf("fork advertised = %v, delete advertised = %v, want %v for both", caps.Fork != nil, caps.Delete != nil, tc.stored)
			}
			if got := agent.ReloadsActiveSessions(); got != tc.stored {
				t.Fatalf("reloads active sessions = %v, want %v", got, tc.stored)
			}
			if tc.stored {
				return
			}
			cwd := t.TempDir()
			session, err := cc.NewSession(ctx, acp.NewSessionRequest{Cwd: cwd})
			if err != nil {
				t.Fatal(err)
			}
			if _, err := cc.ForkSession(ctx, acp.ForkSessionRequest{SessionId: session.SessionId, Cwd: cwd}); !isMethodNotFound(err) {
				t.Fatalf("session/fork without a sessions directory: %v", err)
			}
			if _, err := cc.DeleteSession(ctx, acp.DeleteSessionRequest{SessionId: session.SessionId}); !isMethodNotFound(err) {
				t.Fatalf("session/delete without a sessions directory: %v", err)
			}
		})
	}
}

func isMethodNotFound(err error) bool {
	var rpcErr *acp.RequestError
	return errors.As(err, &rpcErr) && rpcErr.Code == acp.CodeMethodNotFound
}

// contractStore is the helper's session file. Like Pi, the helper writes it
// once the session has a reply and reads it when it is started with --session.
type contractStore struct {
	dir      string
	path     string
	id       string
	cwd      string
	name     string
	messages []json.RawMessage
}

func openContractStore(id string) *contractStore {
	dir := os.Getenv(contractSessionsEnv)
	if dir == "" {
		return nil
	}
	cwd, _ := os.Getwd()
	s := &contractStore{dir: dir, path: filepath.Join(dir, id+".jsonl"), id: id, cwd: cwd}
	if i := slices.Index(os.Args, "--session"); i >= 0 && i+1 < len(os.Args) {
		s.load(os.Args[i+1])
	}
	return s
}

func (s *contractStore) load(path string) {
	data, err := os.ReadFile(path)
	if err != nil {
		return
	}
	s.path = path
	for line := range bytes.Lines(data) {
		var entry struct {
			Type    string          `json:"type"`
			ID      string          `json:"id"`
			Cwd     string          `json:"cwd"`
			Name    string          `json:"name"`
			Message json.RawMessage `json:"message"`
		}
		if json.Unmarshal(line, &entry) != nil {
			continue
		}
		switch entry.Type {
		case "session":
			s.id, s.cwd = entry.ID, entry.Cwd
		case "session_info":
			s.name = entry.Name
		case "message":
			s.messages = append(s.messages, entry.Message)
		}
	}
}

func (s *contractStore) save() {
	entries := []any{map[string]any{"type": "session", "id": s.id, "cwd": s.cwd}}
	if s.name != "" {
		entries = append(entries, map[string]any{"type": "session_info", "name": s.name})
	}
	for _, message := range s.messages {
		entries = append(entries, map[string]any{"type": "message", "message": message})
	}
	var b bytes.Buffer
	for _, entry := range entries {
		line, _ := json.Marshal(entry)
		b.Write(append(line, '\n'))
	}
	_ = os.WriteFile(s.path, b.Bytes(), 0o600)
}

// rename keeps the name for the file. A session without a reply has none yet.
func (s *contractStore) rename(name string) {
	s.name = name
	if len(s.messages) > 0 {
		s.save()
	}
}

// Pi's get_messages returns the same timestamps seen in message_start.
func (s *contractStore) record(prompt string, timestamp int64) {
	for _, message := range []any{
		map[string]any{"role": "user", "timestamp": timestamp, "content": prompt},
		map[string]any{"role": "assistant", "timestamp": timestamp + 1, "content": []any{
			map[string]any{"type": "text", "text": acptest.NormalText},
			map[string]any{"type": "toolCall", "id": contractToolCallID, "name": "bash", "arguments": map[string]any{"command": "pwd"}},
		}},
		map[string]any{
			"role": "toolResult", "toolCallId": contractToolCallID, "toolName": "bash", "isError": false,
			"content": []any{map[string]any{"type": "text", "text": "contract output"}},
		},
	} {
		data, _ := json.Marshal(message)
		s.messages = append(s.messages, data)
	}
	s.save()
}

// fork continues the history as another session with a file of its own.
func (s *contractStore) fork(id string) {
	s.id, s.path = id, filepath.Join(s.dir, id+".jsonl")
	s.save()
}

func TestPiContractHelper(t *testing.T) {
	if os.Getenv("PI_CONTRACT_HELPER") != "1" {
		return
	}
	runPiContractHelper()
	os.Exit(0)
}

func runPiContractHelper() {
	sessionID := contractSessionID
	// Each new stored session needs a distinct id, even when another
	// window's first turn is still running and has no session file yet.
	if os.Getenv(contractSessionsEnv) != "" || os.Getenv("ACP_TCK_AGENT") == "1" {
		sessionID = uuid.NewString()
	}
	if i := slices.Index(os.Args, "--extension"); i >= 0 && i+1 < len(os.Args) {
		data, _ := os.ReadFile(filepath.Join(filepath.Dir(os.Args[i+1]), "mcp.json"))
		var config mcpBridgeConfig
		if json.Unmarshal(data, &config) == nil {
			_ = os.WriteFile(config.StatusPath, []byte(`{"ready":true}`), 0o600)
		}
	}
	store := openContractStore(sessionID)
	if store != nil {
		sessionID = store.id
	}
	scanner := bufio.NewScanner(os.Stdin)
	thinking := "medium"
	name := ""
	if store != nil {
		name = store.name
	}
	for scanner.Scan() {
		var req struct {
			Type    string `json:"type"`
			ID      string `json:"id"`
			Message string `json:"message"`
			Level   string `json:"level"`
			Name    string `json:"name"`
		}
		if json.Unmarshal(scanner.Bytes(), &req) != nil || req.ID == "" {
			continue
		}
		switch req.Type {
		case "get_available_models":
			writePiResponse(req.ID, map[string]any{"models": []any{map[string]any{"provider": "contract", "id": "model", "name": "Contract Model"}}})
		case "get_state":
			id := sessionID
			writePiResponse(req.ID, map[string]any{
				"sessionId":     id,
				"thinkingLevel": thinking, "sessionName": name,
				"model": map[string]any{"provider": "contract", "id": "model"},
			})
		case "get_available_thinking_levels":
			writePiResponse(req.ID, map[string]any{"levels": []string{"off", "medium", "max"}})
		case "get_commands":
			writePiResponse(req.ID, map[string]any{"commands": []any{map[string]any{"name": "check", "description": "Check workspace"}}})
		case "set_model", "set_thinking_level":
			if req.Level != "" {
				thinking = req.Level
			}
			writePiResponse(req.ID, map[string]any{})
		case "abort":
			writePiResponse(req.ID, map[string]any{})
			writePiContract(map[string]any{"type": "agent_settled"})
		case "clone":
			sessionID = contractForkID
			if os.Getenv("ACP_TCK_AGENT") == "1" {
				sessionID = uuid.NewString()
			}
			if store != nil {
				store.fork(sessionID)
			}
			writePiResponse(req.ID, map[string]any{"cancelled": false})
		case "prompt":
			timestamp := time.Now().UnixMilli()
			writePiContract(map[string]any{"type": "message_start", "message": map[string]any{"role": "user", "timestamp": timestamp}})
			writePiContract(map[string]any{"type": "message_start", "message": map[string]any{"role": "assistant", "timestamp": timestamp + 1}})
			writePiDelta("")
			if strings.Contains(req.Message, acptest.CancelPrompt) {
				writePiDelta(acptest.CancelText)
				continue
			}
			writePiDelta(acptest.NormalText)
			writePiContract(map[string]any{
				"type": "tool_execution_start", "toolCallId": contractToolCallID,
				"toolName": "bash", "args": map[string]any{"command": "pwd"},
			})
			writePiContract(map[string]any{
				"type": "tool_execution_end", "toolCallId": contractToolCallID,
				"result": "contract output", "isError": false,
			})
			if store != nil {
				store.record(req.Message, timestamp)
			}
			writePiContract(map[string]any{"type": "message_end", "message": map[string]any{
				"role": "assistant", "provider": "contract", "model": "model", "stopReason": "stop",
				"usage": map[string]any{"input": 2, "output": 5, "reasoning": 1, "cacheRead": 10, "cacheWrite": 3, "totalTokens": 20},
			}})
			writePiContract(map[string]any{"type": "agent_end"})
			writePiContract(map[string]any{"type": "agent_settled"})
			writePiResponse(req.ID, map[string]any{})
		case "get_messages":
			messages := []json.RawMessage{}
			if store != nil {
				messages = append(messages, store.messages...)
			}
			writePiResponse(req.ID, map[string]any{"messages": messages})
		case "set_session_name":
			name = req.Name
			if store != nil {
				store.rename(req.Name)
			}
			writePiContract(map[string]any{"type": "session_info_changed", "name": req.Name})
			writePiResponse(req.ID, nil)
		case "get_session_stats":
			writePiResponse(req.ID, map[string]any{"contextUsage": map[string]any{"tokens": 42, "contextWindow": 1000}})
		default:
			writePiContract(map[string]any{"type": "response", "id": req.ID, "success": false, "error": "unsupported"})
		}
	}
}

func TestForkSessionUsesPiCloneWithoutReplacingSource(t *testing.T) {
	script, dir, env := acptest.CommandHelper(t, "TestPiContractHelper", "PI_CONTRACT_HELPER")
	sessionsDir := t.TempDir()
	source := filepath.Join(sessionsDir, "source.jsonl")
	cwdJSON, _ := json.Marshal(dir)
	data := `{"type":"session","id":"` + contractSessionID + `","cwd":` + string(cwdJSON) + `}` + "\n" +
		`{"type":"message","id":"entry","timestamp":"2026-01-01T00:00:00Z","message":{"role":"user","content":"hello"}}` + "\n"
	if err := os.WriteFile(source, []byte(data), 0o600); err != nil {
		t.Fatal(err)
	}

	agent := New(Options{Path: script, Env: env, SessionsDir: sessionsDir})
	defer agent.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	resp, err := agent.ForkSession(ctx, acp.ForkSessionRequest{
		SessionId: contractSessionID,
		Cwd:       dir,
	})
	if err != nil {
		t.Fatal(err)
	}
	if resp.SessionId != contractForkID {
		t.Fatalf("fork session id = %q, want %q", resp.SessionId, contractForkID)
	}
	if agent.lookup(contractSessionID) != nil {
		t.Fatal("fork unexpectedly created or replaced an in-memory source session")
	}
	if agent.lookup(contractForkID) == nil {
		t.Fatal("forked session was not registered")
	}
}

func TestLiveForkSessionWithInstalledPi(t *testing.T) {
	if os.Getenv("PI_RPC_LIVE") == "" {
		t.Skip("set PI_RPC_LIVE=1 to exercise clone with installed Pi")
	}
	piPath, err := exec.LookPath("pi")
	if err != nil {
		t.Skipf("pi not found: %v", err)
	}

	agentDir := t.TempDir()
	models := `{"providers":{"contract":{"baseUrl":"http://127.0.0.1:1/v1","api":"openai-completions","apiKey":"test","models":[{"id":"model","reasoning":false}]}}}`
	if err := os.WriteFile(filepath.Join(agentDir, "models.json"), []byte(models), 0o600); err != nil {
		t.Fatal(err)
	}
	cwd := t.TempDir()
	sessionsDir := filepath.Join(agentDir, "sessions")
	if err := os.MkdirAll(sessionsDir, 0o700); err != nil {
		t.Fatal(err)
	}
	source := filepath.Join(sessionsDir, "source.jsonl")
	header := map[string]any{
		"type": "session", "version": 3, "id": contractSessionID,
		"timestamp": "2026-01-01T00:00:00Z", "cwd": cwd,
	}
	entry := map[string]any{
		"type": "message", "id": "entry-1", "parentId": nil, "timestamp": "2026-01-01T00:00:01Z",
		"message": map[string]any{"role": "user", "content": "remember", "timestamp": 1767225601000},
	}
	assistant := map[string]any{
		"type": "message", "id": "entry-2", "parentId": "entry-1", "timestamp": "2026-01-01T00:00:02Z",
		"message": map[string]any{
			"role": "assistant", "content": []any{map[string]any{"type": "text", "text": "saved"}},
			"provider": "contract", "model": "model", "api": "openai-completions",
			"usage":      map[string]any{"input": 1, "output": 1, "cacheRead": 0, "cacheWrite": 0, "totalTokens": 2, "cost": map[string]any{"input": 0, "output": 0, "cacheRead": 0, "cacheWrite": 0, "total": 0}},
			"stopReason": "stop", "timestamp": 1767225602000,
		},
	}
	headerJSON, _ := json.Marshal(header)
	entryJSON, _ := json.Marshal(entry)
	assistantJSON, _ := json.Marshal(assistant)
	data := append(append(append(headerJSON, '\n'), append(entryJSON, '\n')...), append(assistantJSON, '\n')...)
	if err := os.WriteFile(source, data, 0o600); err != nil {
		t.Fatal(err)
	}

	t.Setenv("PI_CODING_AGENT_DIR", agentDir)
	agent := New(Options{Path: piPath, Env: os.Environ(), SessionsDir: sessionsDir})
	defer agent.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	serverPath, _, _ := acptest.CommandHelper(t, "TestMCPServerHelper", "ACP_LIVE_MCP_SERVER")
	resp, err := agent.ForkSession(ctx, acp.ForkSessionRequest{
		SessionId: contractSessionID,
		Cwd:       cwd,
		McpServers: []acp.McpServer{{Stdio: &acp.McpServerStdio{
			Name: "fork-live", Command: serverPath,
			Env: []acp.EnvVariable{{Name: "ACP_LIVE_MCP_SERVER", Value: "1"}},
		}}},
	})
	if err != nil {
		t.Fatal(err)
	}
	if resp.SessionId == "" || resp.SessionId == contractSessionID {
		t.Fatalf("invalid cloned session id %q", resp.SessionId)
	}
	if _, ok := findSessionFile(sessionsDir, string(resp.SessionId)); !ok {
		t.Fatalf("Pi did not persist cloned session %q", resp.SessionId)
	}

	t.Run("before first prompt", func(t *testing.T) {
		created, err := agent.NewSession(ctx, acp.NewSessionRequest{Cwd: cwd})
		if err != nil {
			t.Fatal(err)
		}
		source := agent.lookup(created.SessionId)
		forked, err := agent.ForkSession(ctx, acp.ForkSessionRequest{SessionId: created.SessionId, Cwd: cwd})
		if err != nil {
			t.Fatal(err)
		}
		if forked.SessionId == "" || forked.SessionId == created.SessionId {
			t.Fatalf("invalid empty fork id %q", forked.SessionId)
		}
		clone := agent.lookup(forked.SessionId)
		if clone.currentModel != source.currentModel || clone.thinking != source.thinking {
			t.Fatalf("fork changed configuration: %s/%s -> %s/%s", source.currentModel, source.thinking, clone.currentModel, clone.thinking)
		}
		if agent.lookup(created.SessionId) != source || source.isClosed() {
			t.Fatal("fork replaced or closed the source")
		}
	})
}

func writePiDelta(text string) {
	writePiContract(map[string]any{
		"type":                  "message_update",
		"assistantMessageEvent": map[string]any{"type": "text_delta", "delta": text},
	})
}

func writePiResponse(id string, data any) {
	writePiContract(map[string]any{"type": "response", "id": id, "success": true, "data": data})
}

func writePiContract(value any) {
	b, _ := json.Marshal(value)
	_, _ = os.Stdout.Write(append(b, '\n'))
}

func TestACPV2Contract(t *testing.T) { acptest.RunV2(t, newContractAgent) }

func TestACPTCK(t *testing.T) { acptest.ServeTCK(t, newStoredContractAgent) }
