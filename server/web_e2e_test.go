//go:build e2e

package server

import (
	"context"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/adrianliechti/wingman-agent/internal/testenv"
	"github.com/adrianliechti/wingman-agent/pkg/fileuri"
	"github.com/adrianliechti/wingman-agent/pkg/worktree"
	"github.com/coder/websocket"
	"github.com/coder/websocket/wsjson"
)

type webE2EModel struct {
	filePath  string
	imagePath string

	requests      atomic.Int32
	voiceActive   atomic.Int32
	steerRequests atomic.Int32
	scrollBatches atomic.Int32

	steerStarted chan struct{}
	steerRelease chan struct{}
	steerOnce    sync.Once

	cancelObserved chan struct{}
	cancelOnce     sync.Once
	taskReleases   sync.Map
}

func emitE2EEvent(w http.ResponseWriter, event any) {
	data, _ := json.Marshal(event)
	fmt.Fprintf(w, "data: %s\n\n", data)
}

func emitE2ETextResponse(w http.ResponseWriter, id, text string) {
	emitE2ETextDelta(w, id, text, 1)
	finishE2ETextResponse(w, id, text, 2)
}

func emitE2ETextDelta(w http.ResponseWriter, id, text string, sequence int) {
	emitE2EEvent(w, map[string]any{
		"type": "response.output_text.delta", "sequence_number": sequence,
		"item_id": id, "output_index": 0, "content_index": 0, "delta": text,
	})
}

func finishE2ETextResponse(w http.ResponseWriter, id, text string, sequence int) {
	emitE2EEvent(w, map[string]any{
		"type": "response.completed", "sequence_number": sequence,
		"response": map[string]any{
			"output": []any{map[string]any{
				"type": "message", "id": id, "role": "assistant", "status": "completed", "phase": "final_answer",
				"content": []any{map[string]any{"type": "output_text", "text": text, "annotations": []any{}}},
			}},
			"usage": map[string]any{
				"input_tokens": 4, "input_tokens_details": map[string]any{"cached_tokens": 0}, "output_tokens": 2,
			},
		},
	})
	fmt.Fprint(w, "data: [DONE]\n\n")
}

func emitE2EEditResponse(w http.ResponseWriter, path string, body []byte) {
	if !strings.Contains(string(body), "call_write") {
		args, _ := json.Marshal(map[string]any{
			"edits": []map[string]any{{"file_path": path, "old_string": "", "new_string": "created by the browser e2e test\n"}},
		})
		emitE2EEvent(w, map[string]any{
			"type": "response.output_item.done", "sequence_number": 1, "output_index": 0,
			"item": map[string]any{
				"type": "function_call", "id": "fc_write", "call_id": "call_write",
				"name": "edit", "arguments": string(args), "status": "completed",
			},
		})
		emitE2EEvent(w, map[string]any{
			"type": "response.completed", "sequence_number": 2,
			"response": map[string]any{
				"usage": map[string]any{
					"input_tokens": 3, "input_tokens_details": map[string]any{"cached_tokens": 0}, "output_tokens": 1,
				},
			},
		})
		fmt.Fprint(w, "data: [DONE]\n\n")
		return
	}
	emitE2ETextResponse(w, "msg_tool", "Created the requested file")
}

func (m *webE2EModel) handleSteer(w http.ResponseWriter, r *http.Request) {
	if m.steerRequests.Add(1) == 1 {
		emitE2EEvent(w, map[string]any{
			"type": "response.output_text.delta", "sequence_number": 1,
			"item_id": "msg_steer_1", "output_index": 0, "content_index": 0, "delta": "Working",
		})
		if flusher, ok := w.(http.Flusher); ok {
			flusher.Flush()
		}
		m.steerOnce.Do(func() { close(m.steerStarted) })
		select {
		case <-m.steerRelease:
		case <-r.Context().Done():
			return
		}
		emitE2EEvent(w, map[string]any{
			"type": "response.completed", "sequence_number": 2,
			"response": map[string]any{
				"output": []any{map[string]any{
					"type": "message", "id": "msg_steer_1", "role": "assistant", "status": "completed",
					"content": []any{map[string]any{"type": "output_text", "text": "Working", "annotations": []any{}}},
				}},
				"usage": map[string]any{
					"input_tokens": 2, "input_tokens_details": map[string]any{"cached_tokens": 0}, "output_tokens": 1,
				},
			},
		})
		fmt.Fprint(w, "data: [DONE]\n\n")
		return
	}
	emitE2ETextResponse(w, "msg_steer_2", "Steering applied")
}

// Alternate a streaming paragraph with real tool calls. Let the controller
// commit each batch to history, exactly as it does during a long live turn.
func (m *webE2EModel) streamToolBatch(w http.ResponseWriter, r *http.Request) {
	batch := m.scrollBatches.Add(1)
	id := fmt.Sprintf("progress_%d", batch)
	var text strings.Builder
	for i := range 18 {
		delta := fmt.Sprintf("Test group %d, part %d. The compiler finished checking the results. ", batch, i)
		if i%3 == 2 {
			delta += "\n\n"
		}
		text.WriteString(delta)
		emitE2ETextDelta(w, id, delta, i+1)
		w.(http.Flusher).Flush()
		select {
		case <-r.Context().Done():
			return
		case <-time.After(19 * time.Millisecond):
		}
	}
	if batch >= 14 {
		finishE2ETextResponse(w, id, text.String(), 19)
		return
	}
	items := []any{map[string]any{
		"type": "message", "id": id, "role": "assistant", "status": "completed", "phase": "commentary",
		"content": []any{map[string]any{"type": "output_text", "text": text.String(), "annotations": []any{}}},
	}}
	for i := range 3 {
		items = append(items, e2eTaskCall(fmt.Sprintf("check_%d_%d", batch, i), "read", map[string]any{"file_path": "readme-preview.md", "limit": int(batch) + i}))
	}
	emitE2ETaskCalls(w, items...)
}

func (m *webE2EModel) handleElicit(w http.ResponseWriter, body []byte) {
	var req struct {
		Input []map[string]any `json:"input"`
	}
	_ = json.Unmarshal(body, &req)
	for _, item := range req.Input {
		if item["type"] == "function_call_output" {
			output, _ := item["output"].(string)
			emitE2ETextResponse(w, "msg_elicit_done", "You chose: "+strings.TrimSpace(output))
			return
		}
	}

	args, _ := json.Marshal(map[string]any{
		"questions": []any{map[string]any{
			"question": "Which color?",
			"options": []any{
				map[string]any{"label": "Ruby", "description": "warm"},
				map[string]any{"label": "Azure", "description": "cool"},
			},
		}},
	})
	emitE2EEvent(w, map[string]any{
		"type": "response.output_item.done", "sequence_number": 1, "output_index": 0,
		"item": map[string]any{
			"type": "function_call", "id": "fc_elicit", "call_id": "call_elicit",
			"name": "elicit", "arguments": string(args), "status": "completed",
		},
	})
	emitE2EEvent(w, map[string]any{
		"type": "response.completed", "sequence_number": 2,
		"response": map[string]any{
			"usage": map[string]any{
				"input_tokens": 3, "input_tokens_details": map[string]any{"cached_tokens": 0}, "output_tokens": 1,
			},
		},
	})
	fmt.Fprint(w, "data: [DONE]\n\n")
}

func handleComputerFixture(w http.ResponseWriter, body []byte) {
	var request struct {
		Tools []struct{ Type string }
		Input []struct {
			CallID string `json:"call_id"`
			Type   string
			Output json.RawMessage
		}
	}
	if err := json.Unmarshal(body, &request); err != nil {
		http.Error(w, err.Error(), 400)
		return
	}
	enabled := false
	for _, def := range request.Tools {
		enabled = enabled || def.Type == "computer"
	}
	if !enabled {
		// Stopping keeps the tab open, so it must report nothing shared.
		if !strings.Contains(string(body), "no computer target is shared") {
			emitE2ETextResponse(w, "msg_stale_tab", "Stale Computer tab context.")
			return
		}
		emitE2ETextResponse(w, "msg_no_computer", "No computer shared.")
		return
	}
	if !strings.Contains(string(body), "The Computer tab shares") {
		emitE2ETextResponse(w, "msg_missing_tab", "Missing Computer tab context.")
		return
	}
	id, actions := "see_page", `[{"type":"screenshot"}]`
	var before string
	for _, item := range request.Input {
		if item.Type != "computer_call_output" {
			continue
		}
		var shot struct {
			Type, Detail string
			ImageURL     string `json:"image_url"`
		}
		if json.Unmarshal(item.Output, &shot) != nil || shot.Type != "computer_screenshot" || shot.Detail != "original" || !strings.HasPrefix(shot.ImageURL, "data:image/") {
			emitE2ETextResponse(w, "msg_bad_screen", "Invalid computer screenshot.")
			return
		}
		switch item.CallID {
		case "see_page":
			before = shot.ImageURL
			id, actions = "fill_form", `[{"type":"click","x":30,"y":20,"button":"left"},{"type":"type","text":"abc"}]`
		case "fill_form":
			if before != "" && before != shot.ImageURL {
				emitE2ETextResponse(w, "msg_computer", "Saw the updated form.")
			} else {
				emitE2ETextResponse(w, "msg_bad_screen", "Computer screen did not change.")
			}
			return
		}
	}
	item := map[string]any{"type": "computer_call", "id": "cu_" + id, "call_id": id, "actions": json.RawMessage(actions), "status": "completed", "pending_safety_checks": []any{}}
	emitE2EEvent(w, map[string]any{"type": "response.output_item.done", "sequence_number": 1, "output_index": 0, "item": item})
	emitE2EEvent(w, map[string]any{"type": "response.completed", "sequence_number": 2, "response": map[string]any{"output": []any{item}, "usage": map[string]any{"input_tokens": 3, "output_tokens": 1}}})
	fmt.Fprint(w, "data: [DONE]\n\n")
}

func (m *webE2EModel) handler(w http.ResponseWriter, r *http.Request) {
	switch r.URL.Path {
	case "/scout-scroll":
		w.Header().Set("Content-Type", "text/html")
		fmt.Fprint(w, `<!doctype html><title>Top of page</title><body style="height:5000px"
			onscroll="document.title=scrollY?'Scrolled down':'Top of page'">Scroll this page</body>`)
	case "/scout-test":
		w.Header().Set("Content-Type", "text/html")
		fmt.Fprint(w, `<!doctype html><title>Scout fixture</title><body style="margin:0">
			<input style="width:160px;height:50px" oninput="document.title='Typed '+this.value">
			<p>Scout form</p></body>`)
	case "/scout-done":
		w.Header().Set("Content-Type", "text/html")
		fmt.Fprint(w, `<!doctype html><title>Agent visit</title><p>Done</p>`)
	case "/v1/models":
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprint(w, `{"object":"list","data":[{"id":"gpt-5.4","object":"model"},{"id":"gpt-transcribe","object":"model"},{"id":"gpt-realtime-test","object":"model"}]}`)
	case "/v1/realtime":
		m.handleRealtime(w, r)
	case "/voice-stats":
		writeJSON(w, map[string]int32{"active": m.voiceActive.Load()})
	case "/v1/audio/transcriptions":
		file, header, err := r.FormFile("file")
		if err != nil || r.FormValue("model") != "gpt-transcribe" || header.Size <= 44 {
			http.Error(w, "unexpected transcription request", http.StatusBadRequest)
			return
		}
		file.Close()
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprint(w, `{"text":"dictated by voice"}`)
	case "/v1/responses":
		m.requests.Add(1)
		body, _ := io.ReadAll(r.Body)
		w.Header().Set("Content-Type", "text/event-stream")
		if m.handleTaskFixture(w, r, body) {
			return
		}
		switch {
		case strings.Contains(string(body), "computer use fixture"):
			handleComputerFixture(w, body)
		case strings.Contains(string(body), "interleaved scrolling fixture"):
			m.streamToolBatch(w, r)
		case strings.Contains(string(body), "workspace scrolling fixture"):
			const id = "msg_workspace_scroll"
			text := ""
			steps := []string{"", "terminal", "browser", "reading", "closing"}
			for i, step := range steps {
				delta := strings.Repeat("Starting the test.\n\n", 60) + "Before opening workspace."
				if step != "" {
					select {
					case <-m.taskRelease(step).done:
					case <-r.Context().Done():
						return
					}
					delta = "\n\n" + strings.Repeat("More output.\n\n", 12) + "After " + step + "."
				}
				text += delta
				emitE2ETextDelta(w, id, delta, i+1)
				w.(http.Flusher).Flush()
			}
			finishE2ETextResponse(w, id, text, len(steps)+1)
		case strings.Contains(string(body), "scout tab fixture"):
			var request struct {
				Tools []struct{ Name string }
				Input []struct {
					CallID string `json:"call_id"`
					Type   string
					Output any
				}
			}
			if err := json.Unmarshal(body, &request); err != nil {
				http.Error(w, err.Error(), 400)
				return
			}
			for _, def := range request.Tools {
				if def.Name != "browser" {
					continue
				}
				if !strings.Contains(string(body), "The Scout Browser tab is shared") {
					emitE2ETextResponse(w, "msg_missing_tab", "Missing Browser tab context.")
					return
				}
				id, args := "read_tab", `{"action":"state"}`
				for _, item := range request.Input {
					if item.Type != "function_call_output" {
						continue
					}
					if item.CallID == "read_tab" && strings.Contains(fmt.Sprint(item.Output), "Typed abc") {
						id, args = "visit_tab", fmt.Sprintf(`{"action":"navigate","url":"http://%s/scout-done"}`, r.Host)
					}
					if item.CallID == "visit_tab" && strings.Contains(fmt.Sprint(item.Output), "Agent visit") {
						emitE2ETextResponse(w, "msg_visited", "Saw the form and navigated.")
						return
					}
				}
				emitE2EEvent(w, map[string]any{
					"type": "response.output_item.done", "sequence_number": 1, "output_index": 0,
					"item": map[string]any{"type": "function_call", "id": "fc_" + id, "call_id": id, "name": "browser", "arguments": args, "status": "completed"},
				})
				emitE2EEvent(w, map[string]any{"type": "response.completed", "sequence_number": 2, "response": map[string]any{"usage": map[string]any{"input_tokens": 3, "output_tokens": 1}}})
				fmt.Fprint(w, "data: [DONE]\n\n")
				return
			}
			if !strings.Contains(string(body), "Omitted sections (no longer apply): Chat tabs") {
				emitE2ETextResponse(w, "msg_stale_tab", "Stale Browser tab context.")
				return
			}
			emitE2ETextResponse(w, "msg_no_browser", "No browser available.")
		case strings.Contains(string(body), "chat context question"):
			answer := "No chat arrived."
			if strings.Contains(string(body), "attached_chat") && strings.Contains(string(body), "chat context source") {
				answer = "The attached chat arrived."
			}
			emitE2ETextResponse(w, "msg_chat_context", answer)
		case strings.Contains(string(body), "chat context source"), strings.Contains(string(body), "desktop forecast review"):
			emitE2ETextResponse(w, "msg_chat_source", "The heron flies at dawn.")
		case strings.Contains(string(body), "voice conversation fixture"):
			var request struct{ Model string }
			if json.Unmarshal(body, &request) != nil || request.Model != "gpt-5.4" {
				http.Error(w, "voice replaced the coding model", http.StatusBadRequest)
				return
			}
			emitE2ETextResponse(w, "msg_voice", "Voice coding task complete.")
		case strings.Contains(string(body), "progress-only fixture"):
			if strings.Contains(string(body), "Continue the unfinished task from the saved conversation.") {
				emitE2ETextResponse(w, "msg_resumed", "Resumed and completed the fixture.")
				return
			}
			emitE2EEvent(w, map[string]any{
				"type": "response.completed",
				"response": map[string]any{
					"status": "completed",
					"output": []any{map[string]any{
						"type": "message", "id": fmt.Sprintf("msg_progress_%d", m.requests.Load()), "role": "assistant", "status": "completed", "phase": "commentary",
						"content": []any{map[string]any{"type": "output_text", "text": "Now I will run the tests."}},
					}},
				},
			})
		case strings.Contains(string(body), "create e2e-result.txt"):
			emitE2EEditResponse(w, m.filePath, body)
		case strings.Contains(string(body), "create saved-with-session.txt"):
			emitE2EEditResponse(w, "saved-with-session.txt", body)
		case strings.Contains(string(body), "cancel this request"):
			emitE2EEvent(w, map[string]any{
				"type": "response.output_text.delta", "sequence_number": 1,
				"item_id": "msg_cancel", "output_index": 0, "content_index": 0, "delta": "Long-running work",
			})
			if flusher, ok := w.(http.Flusher); ok {
				flusher.Flush()
			}
			<-r.Context().Done()
			m.cancelOnce.Do(func() { close(m.cancelObserved) })
		case strings.Contains(string(body), "work on the other computer"):
			emitE2ETextResponse(w, "msg_remote", "Working at home")
		case strings.Contains(string(body), "initial request"):
			m.handleSteer(w, r)
		case strings.Contains(string(body), "pick a color"):
			m.handleElicit(w, body)
		case strings.Contains(string(body), "explain this selected line") && strings.Contains(string(body), "editable.txt:1") && strings.Contains(string(body), "original"):
			emitE2ETextResponse(w, "msg_line", "Received line context.")
		case strings.Contains(string(body), "show the temporary screenshot"):
			emitE2ETextResponse(w, "msg_screenshot", fmt.Sprintf(
				"| Preview |\n| --- |\n| ![Sidebar](<%s>) |\n\n[Open full size](%s)",
				filepath.ToSlash(m.imagePath), fileuri.FromPath(m.imagePath)))
		case strings.Contains(string(body), "render markdown"):
			emitE2ETextResponse(w, "msg_markdown", "# Migration result\n\n- [x] Streaming\n\n| Language | Status |\n| --- | --- |\n| Go | ready |\n\n```go\npackage main\n\nfunc main() { println(\"ok\") }\n```\n\n```mermaid\ngraph TD; A-->B\n```\n\n```mermaid\nC4Context\n    Person(dev, \"Developer\", \"Uses the app\")\n    System(app, \"Application\", \"Does useful work\")\n    Rel(dev, app, \"Uses\")\n```\n\nMath stays literal: $x^2$.\n\n[Documentation](https://example.com/docs)")
		default:
			http.Error(w, "unknown e2e prompt", http.StatusBadRequest)
		}
	case "/release-task":
		release := m.taskRelease(r.URL.Query().Get("name"))
		release.once.Do(func() { close(release.done) })
		w.WriteHeader(http.StatusNoContent)
	case "/release-steer":
		select {
		case <-m.steerStarted:
		case <-time.After(10 * time.Second):
			http.Error(w, "steering turn did not start", http.StatusGatewayTimeout)
			return
		}
		select {
		case <-m.steerRelease:
		default:
			close(m.steerRelease)
		}
		w.WriteHeader(http.StatusNoContent)
	case "/model-stats":
		writeJSON(w, map[string]int32{"requests": m.requests.Load()})
	case "/cancelled":
		select {
		case <-m.cancelObserved:
			w.WriteHeader(http.StatusNoContent)
		case <-time.After(10 * time.Second):
			http.Error(w, "model request was not cancelled", http.StatusGatewayTimeout)
		}
	default:
		http.NotFound(w, r)
	}
}

func (m *webE2EModel) handleRealtime(w http.ResponseWriter, r *http.Request) {
	conn, err := websocket.Accept(w, r, nil)
	if err != nil {
		return
	}
	defer conn.CloseNow()
	m.voiceActive.Add(1)
	defer m.voiceActive.Add(-1)
	input, delegated, result := false, false, false
	for {
		var event struct {
			Type     string `json:"type"`
			Response struct {
				ToolChoice string `json:"tool_choice"`
			} `json:"response"`
			Item struct {
				Type    string
				Content []struct{ Text string }
			} `json:"item"`
		}
		if err := wsjson.Read(r.Context(), conn, &event); err != nil {
			return
		}
		send := func(value any) bool { return wsjson.Write(r.Context(), conn, value) == nil }
		switch event.Type {
		case "session.update":
			if !send(map[string]any{"type": "session.updated"}) {
				return
			}
		case "input_audio_buffer.append":
			if input {
				continue
			}
			input = true
			if !send(map[string]any{"type": "input_audio_buffer.speech_started"}) {
				return
			}
			if !send(map[string]any{"type": "input_audio_buffer.speech_stopped"}) || !send(map[string]any{"type": "input_audio_buffer.committed"}) {
				return
			}
		case "conversation.item.create":
			for _, part := range event.Item.Content {
				if strings.HasPrefix(part.Text, "[Background agent]") {
					result = true
				}
			}
		case "response.create":
			if !send(map[string]any{"type": "response.created"}) {
				return
			}
			// The reply to the spoken request delegates it to the coding agent.
			if event.Response.ToolChoice == "auto" && !delegated {
				delegated = true
				if !send(map[string]any{"type": "response.done", "response": map[string]any{"status": "completed", "output": []any{map[string]any{"type": "function_call", "name": "background_agent", "call_id": "voice_task", "arguments": `{"text":"voice conversation fixture"}`}}}}) {
					return
				}
				continue
			}
			if result {
				pcm := make([]byte, 24000*2)
				for i := 0; i < len(pcm); i += 2 {
					binary.LittleEndian.PutUint16(pcm[i:], 2000)
				}
				if !send(map[string]any{"type": "response.output_audio.delta", "item_id": "voice_reply", "delta": base64.StdEncoding.EncodeToString(pcm)}) {
					return
				}
				if !send(map[string]any{"type": "response.output_audio.done", "item_id": "voice_reply"}) {
					return
				}
			}
			if !send(map[string]any{"type": "response.done", "response": map[string]any{"status": "completed"}}) {
				return
			}
		}
	}
}

func TestWebUIE2ECodingAgentWorkflows(t *testing.T) {
	if dir := os.Getenv("E2E_STATIC_DIR"); dir != "" {
		previous := StaticFS
		StaticFS = os.DirFS(dir)
		t.Cleanup(func() { StaticFS = previous })
	}
	workDir := t.TempDir()
	if err := os.WriteFile(
		filepath.Join(workDir, "theme-preview.html"),
		[]byte("<!doctype html><title>Theme preview</title><p>Preview</p>"),
		0o644,
	); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(
		filepath.Join(workDir, "readme-preview.md"),
		[]byte("# Markdown preview\n\nRendered **in the browser**.\n"),
		0o644,
	); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(
		filepath.Join(workDir, "logo-preview.svg"),
		[]byte(`<svg xmlns="http://www.w3.org/2000/svg" width="40" height="30"><rect width="40" height="30" fill="rebeccapurple"/></svg>`),
		0o644,
	); err != nil {
		t.Fatal(err)
	}
	pixelPNG, err := base64.StdEncoding.DecodeString("iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAQAAAC1HAwCAAAAC0lEQVR42mNk+A8AAQUBAScY42YAAAAASUVORK5CYII=")
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(workDir, "pixel.png"), pixelPNG, 0o644); err != nil {
		t.Fatal(err)
	}
	previewFiles := map[string]string{
		"preview.pptx":      string(previewOffice(t, "pptx")),
		"preview.docx":      string(previewOffice(t, "docx")),
		"preview.xlsx":      string(previewOffice(t, "xlsx")),
		"preview.pdf":       string(previewPDF("Boarding")),
		"preview.rtf":       `{\rtf1\ansi Welcome to Wingman}`,
		"data-preview.json": `{ "project": "wingman", "features": ["preview", "edit"] }`,
		"data-preview.yaml": "project: wingman\nfeatures:\n  - preview\n  - edit\n",
		"data-preview.toml": "project = \"wingman\"\nfeatures = [\"preview\", \"edit\"]\n[server]\nport = 8080\n",
		"data-preview.xml":  "<config><project>wingman</project><preview enabled=\"true\"><format>xml</format><format>svg</format></preview></config>",
		"data-preview.csv":  "name,status\nmarkdown,ready\nsvg,ready\n",
		"data-preview.tsv":  "name\tstatus\njson\tready\nyaml\tready\n",
		"flow-preview.mmd":  "flowchart LR\n  Source --> Preview\n  Preview --> Browser\n",
	}
	for name, content := range previewFiles {
		if err := os.WriteFile(filepath.Join(workDir, name), []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(
		filepath.Join(workDir, "editable.txt"),
		[]byte("original\n"),
		0o644,
	); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(
		filepath.Join(workDir, "completion.go"),
		[]byte("package main\n"),
		0o644,
	); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(
		filepath.Join(workDir, "syntax-highlight.sh"),
		[]byte("#!/usr/bin/env bash\nif [ -n \"$HOME\" ]; then\n  echo \"ready\"\nfi\n"),
		0o644,
	); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(
		filepath.Join(workDir, "go.mod"),
		[]byte("module example.com/wingman-e2e\n\ngo 1.24\n"),
		0o644,
	); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(filepath.Join(workDir, "nested"), 0o755); err != nil {
		t.Fatal(err)
	}
	model := &webE2EModel{
		filePath:       filepath.Join(workDir, "e2e-result.txt"),
		imagePath:      filepath.Join(t.TempDir(), "session screenshot.png"),
		steerStarted:   make(chan struct{}),
		steerRelease:   make(chan struct{}),
		cancelObserved: make(chan struct{}),
	}
	if err := os.WriteFile(model.imagePath, pixelPNG, 0o600); err != nil {
		t.Fatal(err)
	}
	modelServer := httptest.NewServer(http.HandlerFunc(model.handler))
	defer modelServer.Close()
	t.Setenv("WINGMAN_URL", modelServer.URL)
	t.Setenv("WINGMAN_MODEL", "gpt-5.4")

	ctx := t.Context()
	// The browser tests cover the desktop app's server, whose windows may
	// move between projects.
	// Exercise the desktop picker without opening the macOS picker or
	// capturing the host: every pick shares the main display.
	app, err := New(ctx, workDir, &ServerOptions{NoBrowser: true, Projects: true, ComputerPicker: func(context.Context) (DesktopSurface, error) {
		display := newTestPicked("Display 1 (main)")
		display.kind = "display"
		display.allowed.Store(true)
		return display, nil
	}})
	if err != nil {
		t.Fatal(err)
	}
	defer app.Close()
	// A second project, which a window may switch to.
	otherProject := filepath.Join(t.TempDir(), "fleet-other")
	if err := os.Mkdir(otherProject, 0o755); err != nil {
		t.Fatal(err)
	}
	// Real saved changes, independent of the other browser tests' workspace.
	worktreeProject := t.TempDir()
	writeWorktreeFile(t, worktreeProject, "readme.txt", "Original heading\n")
	writeWorktreeFile(t, worktreeProject, "notes.txt", "Keep this note\n")
	testenv.InitRepository(t, worktreeProject)
	child, err := worktree.Open(ctx, worktreeProject, "abcde123-9876")
	if err != nil {
		t.Fatal(err)
	}
	defer child.Close()
	if _, err := child.Create(ctx); err != nil {
		t.Fatal(err)
	}
	writeWorktreeFile(t, child.Dir, "readme.txt", "Updated heading\n")
	writeWorktreeFile(t, child.Dir, "notes.txt", "Review this note\n")
	if _, err := child.Collect(ctx); err != nil {
		t.Fatal(err)
	}
	web := httptest.NewServer(app)
	defer web.Close()

	playwrightArgs := []string{"playwright", "test", "e2e/web.spec.ts", "e2e/chat.spec.ts", "--config", "playwright.config.ts"}
	if browser := os.Getenv("E2E_BROWSER"); browser != "" {
		playwrightArgs = append(playwrightArgs, "--browser", browser)
	}
	grepPattern := os.Getenv("E2E_GREP")
	if grepPattern != "" {
		playwrightArgs = append(playwrightArgs, "--grep", grepPattern)
	}
	cmd := exec.CommandContext(ctx, "npx", playwrightArgs...)
	cmd.Dir = filepath.Join("ui")
	// The native app creates one managed directory for each new session.
	sessionFolders, err := json.Marshal([]string{testSessionFolder(t), testSessionFolder(t), testSessionFolder(t)})
	if err != nil {
		t.Fatal(err)
	}
	cmd.Env = append(os.Environ(),
		"E2E_BASE_URL="+web.URL,
		"E2E_INSTANCE="+app.InstanceID(),
		"E2E_CONTROL_URL="+modelServer.URL,
		"E2E_WORKSPACE="+workDir,
		"E2E_OTHER_PROJECT="+otherProject,
		"E2E_SESSION_FOLDERS="+string(sessionFolders),
		"E2E_WORKTREE_PROJECT="+worktreeProject,
	)
	output, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("playwright after %d model requests: %v\n%s", model.requests.Load(), err, output)
	}
	if grepPattern != "" {
		return
	}

	content, err := os.ReadFile(model.filePath)
	if err != nil {
		t.Fatalf("coding tool did not create file: %v", err)
	}
	if string(content) != "created by the browser e2e test\n" {
		t.Fatalf("created file = %q", content)
	}
}
