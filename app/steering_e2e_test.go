//go:build e2e

package main

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/adrianliechti/wingman-agent/internal/testenv"
	"github.com/adrianliechti/wingman-agent/pkg/code"
	"github.com/adrianliechti/wingman-agent/pkg/external"
	"github.com/adrianliechti/wingman-agent/pkg/external/agy"
	"github.com/adrianliechti/wingman-agent/pkg/external/claude"
	"github.com/adrianliechti/wingman-agent/pkg/external/codex"
	"github.com/adrianliechti/wingman-agent/pkg/external/pi"
)

func desktopTestEnv(t *testing.T) []string {
	t.Helper()
	browserEnv := os.Environ() // keep Playwright's browser cache
	// Resolve Node before changing HOME. Otherwise a version manager can
	// try to install a new runtime when a CLI starts via /usr/bin/env node.
	if out, err := exec.CommandContext(t.Context(), "node", "-p", "process.execPath").Output(); err == nil {
		if node := strings.TrimSpace(string(out)); filepath.IsAbs(node) {
			t.Setenv("PATH", filepath.Dir(node)+string(os.PathListSeparator)+os.Getenv("PATH"))
		}
	}
	testenv.UserHome(t)
	testenv.WingmanHome(t)
	return browserEnv
}

// Run the desktop launcher, its workspace host and Wingman's Codex ACP
// adapter against an installed Codex CLI. Only the model is scripted.
func TestDesktopCodexSteering(t *testing.T) {
	bin, err := exec.LookPath(codex.BinPath())
	if err != nil {
		t.Skipf("Codex CLI unavailable: %v", err)
	}
	t.Run("built-in", func(t *testing.T) { testDesktopCodex(t, bin, "") })
	t.Run("stdio", func(t *testing.T) {
		bridge := filepath.Join(t.TempDir(), "wingman.exe")
		cmd := exec.CommandContext(t.Context(), "go", "build", "-buildvcs=false", "-o", bridge, "../cmd/wingman")
		if output, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("build ACP bridge: %v\n%s", err, output)
		}
		testDesktopCodex(t, bin, bridge)
	})
}

func testDesktopCodex(t *testing.T, bin, bridge string) {
	browserEnv := desktopTestEnv(t)
	agent := "Codex"
	if bridge != "" {
		// A distinct menu entry proves this test did not pick up the
		// automatically detected in-process adapter.
		agent = "Codex stdio"
		defs := []code.AgentDef{{Name: agent, Command: bridge, Args: []string{"acp", "codex"}}}
		data, err := json.Marshal(defs)
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(os.Getenv("WINGMAN_HOME"), "agents.json"), data, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	t.Setenv("WINGMAN_CODEX_PATH", bin)
	t.Setenv("OPENAI_API_KEY", "")
	t.Setenv("CODEX_API_KEY", "")
	t.Setenv("CODEX_HOME", t.TempDir())

	model := newDesktopModel(t, "gpt-5.5", true)
	config := fmt.Sprintf(`model = "gpt-5.5"
model_provider = "test"
cli_auth_credentials_store = "ephemeral"
check_for_update_on_startup = false
analytics.enabled = false
feedback.enabled = false
[model_providers.test]
name = "Test"
base_url = "%s/v1"
wire_api = "responses"
[features]
instant_interrupt = true
api_key_model_discovery = false
apps = false
remote_plugin = false
shell_snapshot = false
daemon_auto_start = false
`, model.URL)
	if err := os.WriteFile(filepath.Join(os.Getenv("CODEX_HOME"), "config.toml"), []byte(config), 0o600); err != nil {
		t.Fatal(err)
	}

	runDesktopSteering(t, browserEnv, agent, model)
}

// Claude has no live steering capability. Enter during a reply must join
// the follow-up queue, behind work explicitly queued with Alt+Enter.
func TestDesktopClaudeQueue(t *testing.T) {
	bin, err := exec.LookPath(claude.BinPath())
	if err != nil {
		t.Skipf("Claude CLI unavailable: %v", err)
	}
	browserEnv := desktopTestEnv(t)
	t.Setenv("WINGMAN_CLAUDE_PATH", bin)
	t.Setenv("CLAUDE_CONFIG_DIR", t.TempDir())
	t.Setenv("CLAUDECODE", "")
	const modelID = "claude-sonnet-4-6"

	gateway := newDesktopModel(t, modelID, false)
	for key, value := range claude.BuildVars(&claude.ClaudeConfig{BaseURL: gateway.URL, AuthToken: "test", DefaultModel: modelID}) {
		t.Setenv(key, value)
	}
	runDesktopSteering(t, browserEnv, "Claude", gateway)
}

// Antigravity goes through Wingman's ACP v1 to v2 bridge.
func TestDesktopAntigravityQueue(t *testing.T) {
	bin, err := exec.LookPath(agy.BinPath())
	if err != nil {
		t.Skipf("Antigravity CLI unavailable: %v", err)
	}
	browserEnv := desktopTestEnv(t)
	if err := agy.WriteSettings(filepath.Join(os.Getenv("HOME"), ".gemini")); err != nil {
		t.Fatal(err)
	}
	t.Setenv("WINGMAN_ANTIGRAVITY_PATH", bin)
	for _, key := range []string{"AGY_ADC_AUTH", "GEMINI_API_KEY", "GOOGLE_GEMINI_BASE_URL", "AGY_LLM_GATEWAY_HEADERS", "AGY_LLM_GATEWAY_EXTRA_MODELS"} {
		t.Setenv(key, "")
	}
	const modelID = "gemini-3.1-pro-preview"
	gateway := newDesktopModel(t, modelID, false)
	t.Setenv("AGY_LLM_GATEWAY_URL", gateway.URL)
	t.Setenv("AGY_LLM_GATEWAY_API_KEY", "test")
	t.Setenv("AGY_LLM_GATEWAY_MODELS", modelID)
	t.Setenv("AGY_CLI_DISABLE_AUTO_UPDATE", "1")
	runDesktopSteering(t, browserEnv, "Antigravity", gateway)
}

func TestDesktopCopilotQueue(t *testing.T) {
	bin, err := exec.LookPath(external.LookupPath("copilot", "copilot"))
	if err != nil {
		t.Skipf("Copilot CLI unavailable: %v", err)
	}
	browserEnv := desktopTestEnv(t)
	t.Setenv("WINGMAN_COPILOT_PATH", bin)
	t.Setenv("COPILOT_HOME", t.TempDir())
	for _, key := range []string{"GH_TOKEN", "GITHUB_TOKEN", "COPILOT_GITHUB_TOKEN", "GITHUB_COPILOT_TOKEN", "COPILOT_PROVIDER_TYPE"} {
		t.Setenv(key, "")
	}
	const modelID = "gpt-5.5"
	gateway := newDesktopModel(t, modelID, false)
	t.Setenv("COPILOT_PROVIDER_BASE_URL", gateway.URL+"/v1")
	t.Setenv("COPILOT_PROVIDER_API_KEY", "test")
	t.Setenv("COPILOT_MODEL", modelID)
	t.Setenv("COPILOT_PROVIDER_MAX_PROMPT_TOKENS", "400000")
	t.Setenv("COPILOT_PROVIDER_MAX_OUTPUT_TOKENS", "128000")
	t.Setenv("COPILOT_OFFLINE", "true")
	runDesktopSteering(t, browserEnv, "Copilot", gateway)
}

func TestDesktopPiQueue(t *testing.T) {
	bin, err := exec.LookPath(pi.BinPath())
	if err != nil {
		t.Skipf("Pi CLI unavailable: %v", err)
	}
	browserEnv := desktopTestEnv(t)
	dir := t.TempDir()
	t.Setenv("WINGMAN_PI_PATH", bin)
	t.Setenv("PI_CODING_AGENT_DIR", dir)
	t.Setenv("OPENAI_API_KEY", "")
	t.Setenv("ANTHROPIC_API_KEY", "")
	const modelID = "test-model"
	gateway := newDesktopModel(t, modelID, false)
	err = pi.WriteModels(dir, &pi.PiConfig{BaseURL: gateway.URL, AuthToken: "test", Models: []string{modelID}})
	if err != nil {
		t.Fatal(err)
	}
	settings := []byte(`{"defaultProvider":"wingman","defaultModel":"test-model"}`)
	if err := os.WriteFile(filepath.Join(dir, "settings.json"), settings, 0o600); err != nil {
		t.Fatal(err)
	}
	runDesktopSteering(t, browserEnv, "Pi", gateway)
}

// The real CLIs use four different streaming APIs. Verify the same three
// inputs at the model boundary, including order and multiplicity.
type desktopModel struct {
	t       *testing.T
	URL     string
	id      string
	calls   atomic.Int32
	release chan struct{}
}

func newDesktopModel(t *testing.T, id string, steers bool) *desktopModel {
	t.Helper()
	m := &desktopModel{t: t, id: id}
	mux := http.NewServeMux()
	if !steers {
		m.release = make(chan struct{})
		resume := sync.OnceFunc(func() { close(m.release) })
		mux.HandleFunc("POST /release", func(w http.ResponseWriter, _ *http.Request) {
			resume()
			w.WriteHeader(http.StatusNoContent)
		})
	}
	mux.HandleFunc("/v1/models", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprintf(w, `{"object":"list","data":[{"id":%q,"object":"model","type":"model","display_name":%q}],"has_more":false}`, id, id)
	})
	mux.HandleFunc("POST /v1/responses", m.respond)
	mux.HandleFunc("POST /v1/messages", m.respond)
	mux.HandleFunc("POST /v1/chat/completions", m.respond)
	mux.HandleFunc("POST /v1beta/models/", m.respond)
	server := httptest.NewServer(mux)
	t.Cleanup(server.Close)
	m.URL = server.URL
	t.Setenv("WINGMAN_URL", m.URL)
	t.Setenv("WINGMAN_TOKEN", "test")
	t.Setenv("WINGMAN_MODEL", id)
	return m
}

// User content may be a plain string, structured parts or a block with
// context supplied by the CLI. Match just the phrases sent by Playwright.
var desktopInput = regexp.MustCompile(`Start the summary\.|Translate it next\.|Use bullet points\.`)

func (m *desktopModel) respond(w http.ResponseWriter, r *http.Request) {
	type message struct {
		Role           string
		Content, Parts json.RawMessage
	}
	var req struct {
		Input, Messages, Contents []message
		Tools                     []json.RawMessage
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		m.t.Errorf("decode model request: %v", err)
		http.Error(w, "invalid request", http.StatusBadRequest)
		return
	}
	w.Header().Set("Content-Type", "text/event-stream")
	if strings.HasPrefix(r.URL.Path, "/v1beta/models/") && len(req.Tools) == 0 {
		// Antigravity also asks a tool-free model for a title.
		fmt.Fprintf(w, "data: "+`{"candidates":[{"index":0,"finishReason":"STOP","content":{"role":"model","parts":[{"text":"Summary"}]}}],"modelVersion":%q}`+"\n\n", m.id)
		return
	}
	var got []string
	for _, msg := range slices.Concat(req.Input, req.Messages, req.Contents) {
		if msg.Role == "user" {
			got = append(got, desktopInput.FindAllString(string(msg.Content), -1)...)
			got = append(got, desktopInput.FindAllString(string(msg.Parts), -1)...)
		}
	}
	if len(got) == 0 {
		http.Error(w, "background request", http.StatusBadRequest)
		return
	}
	messages := []string{"Start the summary.", "Translate it next.", "Use bullet points."}
	replies := []string{"Writing the summary.", "Translation complete.", "Used bullet points."}
	if m.release == nil {
		messages[1], messages[2] = messages[2], messages[1]
		replies[1], replies[2] = replies[2], replies[1]
	}
	n := int(m.calls.Add(1))
	if n > len(messages) || !slices.Equal(got, messages[:n]) {
		m.t.Errorf("model request %d has user inputs %q", n, got)
		http.Error(w, "unexpected input", http.StatusBadRequest)
		return
	}
	text := replies[n-1]
	// With steering, release is nil and the CLI must interrupt the
	// request. Otherwise Playwright releases it after seeing both queued
	// messages, so a fast model cannot make the test pass by accident.
	finish := func() bool {
		if n != 1 {
			return true
		}
		w.(http.Flusher).Flush()
		select {
		case <-m.release:
			return true
		case <-r.Context().Done():
		case <-m.t.Context().Done():
		}
		return false
	}
	switch r.URL.Path {
	case "/v1/chat/completions":
		fmt.Fprintf(w, "data: "+`{"id":"chatcmpl-%d","model":%q,"object":"chat.completion.chunk","choices":[{"index":0,"delta":{"role":"assistant","content":%q},"finish_reason":null}]}`+"\n\n", n, m.id, text)
		if !finish() {
			return
		}
		fmt.Fprintf(w, "data: "+`{"id":"chatcmpl-%d","model":%q,"object":"chat.completion.chunk","choices":[{"index":0,"delta":{},"finish_reason":"stop"}],"usage":{"prompt_tokens":12,"completion_tokens":8,"total_tokens":20}}`+"\n\ndata: [DONE]\n\n", n, m.id)
	case "/v1/responses":
		emit := func(event string) { fmt.Fprintf(w, "data: %s\n\n", event) }
		emit(fmt.Sprintf(`{"type":"response.created","response":{"id":"resp_%d"}}`, n))
		emit(fmt.Sprintf(`{"type":"response.output_item.added","output_index":0,"item":{"id":"msg_%d","type":"message","role":"assistant","content":[]}}`, n))
		emit(fmt.Sprintf(`{"type":"response.output_text.delta","item_id":"msg_%d","output_index":0,"content_index":0,"delta":%q}`, n, text))

		if !finish() {
			return
		}
		emit(fmt.Sprintf(`{"type":"response.output_item.done","output_index":0,"item":{"id":"msg_%d","type":"message","role":"assistant","phase":"final_answer","content":[{"type":"output_text","text":%q}]}}`, n, text))
		emit(fmt.Sprintf(`{"type":"response.completed","response":{"id":"resp_%d","status":"completed"}}`, n))
	case "/v1/messages":
		emit := func(name, data string) { fmt.Fprintf(w, "event: %s\ndata: %s\n\n", name, data) }
		emit("message_start", fmt.Sprintf(`{"type":"message_start","message":{"id":"msg_%d","type":"message","role":"assistant","model":%q,"content":[],"stop_reason":null,"stop_sequence":null,"usage":{"input_tokens":12,"output_tokens":1}}}`, n, m.id))
		emit("content_block_start", `{"type":"content_block_start","index":0,"content_block":{"type":"text","text":""}}`)
		emit("content_block_delta", fmt.Sprintf(`{"type":"content_block_delta","index":0,"delta":{"type":"text_delta","text":%q}}`, text))

		if !finish() {
			return
		}
		emit("content_block_stop", `{"type":"content_block_stop","index":0}`)
		emit("message_delta", `{"type":"message_delta","delta":{"stop_reason":"end_turn","stop_sequence":null},"usage":{"output_tokens":6}}`)
		emit("message_stop", `{"type":"message_stop"}`)
	default: // Gemini streamGenerateContent
		fmt.Fprintf(w, "data: "+`{"candidates":[{"index":0,"content":{"role":"model","parts":[{"text":%q}]}}],"modelVersion":%q}`+"\n\n", text, m.id)
		if !finish() {
			return
		}
		fmt.Fprintf(w, "data: "+`{"candidates":[{"index":0,"finishReason":"STOP","content":{"role":"model","parts":[{"text":""}]}}],"usageMetadata":{"promptTokenCount":10,"candidatesTokenCount":4,"totalTokenCount":14},"modelVersion":%q}`+"\n\n", m.id)
	}
}

func runDesktopSteering(t *testing.T, browserEnv []string, agent string, model *desktopModel) {
	t.Helper()
	hosts := newTestHosts(t, hostsThatStay)
	window := httptest.NewServer(newTestApp(hosts))
	t.Cleanup(window.Close)
	// A new origin also clears the browser's view of the session. Stop the
	// first host so the new one must restore the conversation from disk.
	reopen := sync.OnceValue(func() *App {
		hosts.stopAll()
		return newTestApp(hosts)
	})
	restarted := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		reopen().ServeHTTP(w, r)
	}))
	t.Cleanup(restarted.Close)
	args := []string{"playwright", "test", "e2e/desktop.spec.ts", "--output", t.TempDir()}
	if browser := os.Getenv("E2E_BROWSER"); browser != "" {
		args = append(args, "--browser", browser)
	}
	ctx, cancel := context.WithTimeout(t.Context(), time.Minute)
	defer cancel()
	cmd := exec.CommandContext(ctx, "npx", args...)
	cmd.Dir = filepath.Join("..", "server", "ui")
	cmd.Env = append(browserEnv, "E2E_BASE_URL="+window.URL, "E2E_RESTART_URL="+restarted.URL,
		"E2E_DESKTOP_AGENT="+agent, "E2E_RELEASE_URL="+model.URL+"/release")
	if output, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("desktop after %d model requests: %v\n%s", model.calls.Load(), err, output)
	}
	if model.calls.Load() != 3 {
		t.Fatalf("got %d model requests, want exactly three", model.calls.Load())
	}
	if hosts.started.Load() != 2 {
		t.Fatalf("started %d hosts, want a fresh host on reopen", hosts.started.Load())
	}
}
