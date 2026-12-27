package acp

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"sync"
	"testing"
	"time"

	"github.com/adrianliechti/wingman-agent/pkg/acp"
	"github.com/adrianliechti/wingman-agent/pkg/code"
	"github.com/adrianliechti/wingman-agent/pkg/harness"
	"github.com/adrianliechti/wingman-agent/pkg/harness/tool"
)

// adapterProtocolAgent is a scripted agent. The host reaches it the way it
// reaches any agent that runs in this process.
type adapterProtocolAgent struct {
	caps acp.SessionCapabilities

	mu             sync.Mutex
	conn           acp.ClientConnection
	listCursors    []string
	resumes        []acp.ResumeSessionRequest
	newCalls       int
	configRequests []acp.SetSessionConfigOptionRequest
	options        []acp.SessionConfigOption
	promptFn       func(context.Context, acp.PromptRequest) (acp.TurnResult, error)
	// resumeFn replays the session's history through update, with the
	// context of the request.
	resumeFn func(context.Context, acp.ResumeSessionRequest) (acp.ResumeSessionResponse, error)
}

var _ acp.Agent = (*adapterProtocolAgent)(nil)

func (a *adapterProtocolAgent) SetClientConnection(conn acp.ClientConnection) {
	a.mu.Lock()
	a.conn = conn
	a.mu.Unlock()
}

// update reports a change of a session to the host.
func (a *adapterProtocolAgent) update(ctx context.Context, id acp.SessionId, update acp.SessionUpdate) error {
	a.mu.Lock()
	conn := a.conn
	a.mu.Unlock()
	return conn.SessionUpdate(ctx, acp.SessionNotification{SessionId: id, Update: update})
}

func (a *adapterProtocolAgent) Initialize(context.Context, acp.InitializeRequest) (acp.InitializeResponse, error) {
	caps := a.caps
	return acp.InitializeResponse{
		Info:         acp.Implementation{Name: "scripted", Version: "1"},
		Capabilities: &acp.AgentCapabilities{Session: &caps},
	}, nil
}

func (a *adapterProtocolAgent) Login(context.Context, acp.LoginRequest) (acp.LoginResponse, error) {
	return acp.LoginResponse{}, nil
}

func (a *adapterProtocolAgent) Logout(context.Context, acp.LogoutRequest) (acp.LogoutResponse, error) {
	return acp.LogoutResponse{}, nil
}

func (a *adapterProtocolAgent) ListSessions(_ context.Context, req acp.ListSessionsRequest) (acp.ListSessionsResponse, error) {
	cursor := ""
	if req.Cursor != nil {
		cursor = *req.Cursor
	}
	a.mu.Lock()
	a.listCursors = append(a.listCursors, cursor)
	a.mu.Unlock()
	if cursor == "" {
		next := "page-2"
		return acp.ListSessionsResponse{
			Sessions:   []acp.SessionInfo{{SessionId: "one", Cwd: *req.Cwd}},
			NextCursor: &next,
		}, nil
	}
	return acp.ListSessionsResponse{Sessions: []acp.SessionInfo{{SessionId: "two", Cwd: *req.Cwd}}}, nil
}

func (a *adapterProtocolAgent) ResumeSession(ctx context.Context, req acp.ResumeSessionRequest) (acp.ResumeSessionResponse, error) {
	a.mu.Lock()
	a.resumes = append(a.resumes, req)
	a.mu.Unlock()
	if a.resumeFn != nil {
		return a.resumeFn(ctx, req)
	}
	return acp.ResumeSessionResponse{}, nil
}

func (a *adapterProtocolAgent) resumeCalls() []acp.ResumeSessionRequest {
	a.mu.Lock()
	defer a.mu.Unlock()
	return append([]acp.ResumeSessionRequest(nil), a.resumes...)
}

func (a *adapterProtocolAgent) NewSession(context.Context, acp.NewSessionRequest) (acp.NewSessionResponse, error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.newCalls++
	return acp.NewSessionResponse{SessionId: acp.SessionId(fmt.Sprintf("new-%d", a.newCalls)), ConfigOptions: a.options}, nil
}

func (a *adapterProtocolAgent) CloseSession(context.Context, acp.CloseSessionRequest) (acp.CloseSessionResponse, error) {
	return acp.CloseSessionResponse{}, nil
}

func (a *adapterProtocolAgent) SetSessionConfigOption(_ context.Context, req acp.SetSessionConfigOptionRequest) (acp.SetSessionConfigOptionResponse, error) {
	if req.ValueId == nil {
		return acp.SetSessionConfigOptionResponse{}, fmt.Errorf("expected select value")
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	a.configRequests = append(a.configRequests, req)
	options := cloneOptionsWithCurrent(a.options, req.ValueId.ConfigId, req.ValueId.Value)
	a.options = options
	return acp.SetSessionConfigOptionResponse{ConfigOptions: options}, nil
}

func (a *adapterProtocolAgent) configCalls() []acp.SetSessionConfigOptionRequest {
	a.mu.Lock()
	defer a.mu.Unlock()
	return append([]acp.SetSessionConfigOptionRequest(nil), a.configRequests...)
}

func (a *adapterProtocolAgent) Prompt(ctx context.Context, req acp.PromptRequest) (acp.TurnResult, error) {
	if a.promptFn != nil {
		return a.promptFn(ctx, req)
	}
	return acp.TurnResult{StopReason: acp.StopReasonEndTurn}, nil
}

func newAdapterForTest(t *testing.T, remote acp.Agent) *Agent {
	t.Helper()
	a, err := NewInProcess(context.Background(), &code.Workspace{RootPath: t.TempDir()}, code.AgentDef{Name: "test"}, remote, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = a.Close() })
	return a
}

// wireTap counts what the host sends to its agent.
type wireTap struct {
	in io.Reader

	mu      sync.Mutex
	partial []byte
	methods map[string]int
}

func (w *wireTap) Read(p []byte) (int, error) {
	n, err := w.in.Read(p)
	w.mu.Lock()
	w.partial = append(w.partial, p[:n]...)
	for {
		line, rest, whole := bytes.Cut(w.partial, []byte("\n"))
		if !whole {
			break
		}
		var frame struct {
			Method string `json:"method"`
		}
		if json.Unmarshal(line, &frame) == nil && frame.Method != "" {
			w.methods[frame.Method]++
		}
		w.partial = rest
	}
	w.mu.Unlock()
	return n, err
}

// sent returns how often the host has sent method. A frame counts once the
// agent has read past it: ask after a request that followed it was answered.
func (w *wireTap) sent(method string) int {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.methods[method]
}

// newTappedAdapterForTest is newAdapterForTest with a tap on the wire.
func newTappedAdapterForTest(t *testing.T, remote acp.Agent) (*Agent, *wireTap) {
	t.Helper()
	tap := &wireTap{methods: map[string]int{}}
	a, err := newPiped(context.Background(), &code.Workspace{RootPath: t.TempDir()}, code.AgentDef{Name: "test"}, nil,
		func(out io.Writer, in io.Reader) <-chan struct{} {
			tap.in = in
			return acp.NewAgentConnection(remote, out, tap).Done()
		})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = a.Close() })
	return a, tap
}

// newPeerForTest connects the host to a peer that answers initialize with a
// protocol version of its own choosing.
func newPeerForTest(t *testing.T, version acp.ProtocolVersion) (*Agent, error) {
	t.Helper()
	return newPiped(context.Background(), &code.Workspace{RootPath: t.TempDir()}, code.AgentDef{Name: "peer"}, nil,
		func(out io.Writer, in io.Reader) <-chan struct{} {
			return acp.NewConnection(func(_ context.Context, method string, _ json.RawMessage) (any, error) {
				if method != acp.MethodInitialize {
					return nil, acp.NewMethodNotFound(method)
				}
				return acp.InitializeResponse{
					ProtocolVersion: version,
					Info:            acp.Implementation{Name: "peer", Version: "1"},
					Capabilities:    &acp.AgentCapabilities{Session: &acp.SessionCapabilities{}},
				}, nil
			}, out, in).Done()
		})
}

func TestPreSessionUpdateIsAppliedAfterNewSessionResponse(t *testing.T) {
	remote := &adapterProtocolAgent{}
	a := newAdapterForTest(t, remote)
	a.SessionUpdate(context.Background(), acp.SessionNotification{SessionId: "new-1", Update: acp.SessionUpdate{
		AvailableCommandsUpdate: &acp.AvailableCommandsUpdate{AvailableCommands: []acp.AvailableCommand{{Name: "review"}}},
	}})

	id, err := a.NewSession(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	commands := a.Commands(id)
	if len(commands) != 1 || commands[0].Name != "review" {
		t.Fatalf("commands = %#v", commands)
	}
}

func selectOptions(category acp.SessionConfigOptionCategory, id, current string, values ...string) acp.SessionConfigOption {
	choices := make(acp.SessionConfigSelectOptionsUngrouped, 0, len(values))
	for _, value := range values {
		choices = append(choices, acp.SessionConfigSelectOption{Name: value, Value: acp.SessionConfigValueId(value)})
	}
	option := acp.SelectConfigOption(acp.SessionConfigId(id), id, current, choices)
	option.Select.Category = &category
	return option
}

func TestConfigOptionIDsRemainSessionScoped(t *testing.T) {
	option := func(id string) []acp.SessionConfigOption {
		return []acp.SessionConfigOption{selectOptions(acp.SessionConfigOptionCategoryModel, id, "small", "small", "large")}
	}
	remote := &adapterProtocolAgent{options: option("first-model")}
	a := newAdapterForTest(t, remote)
	first, err := a.NewSession(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	remote.mu.Lock()
	remote.options = option("second-model")
	remote.mu.Unlock()
	if _, err := a.NewSession(context.Background()); err != nil {
		t.Fatal(err)
	}
	if err := a.SetModel(context.Background(), first, "large"); err != nil {
		t.Fatal(err)
	}
	requests := remote.configCalls()
	if len(requests) != 1 || string(requests[0].ValueId.ConfigId) != "first-model" {
		t.Fatalf("config requests = %#v", requests)
	}
}

// The mode of a session is its mode config option: reading and setting the
// mode read and set that option, and the agent changes the mode by updating it.
func TestModeIsTheSessionsModeConfigOption(t *testing.T) {
	remote := &adapterProtocolAgent{options: []acp.SessionConfigOption{
		selectOptions(acp.SessionConfigOptionCategoryModel, "model", "small", "small", "large"),
		acp.ModeConfigOption([]acp.ModeInfo{{ID: "plan", Name: "Plan", Description: "Read only"}, {ID: "code", Name: "Code"}}, "plan", ""),
	}}
	a := newAdapterForTest(t, remote)
	id, err := a.NewSession(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	modes, current := a.Modes(id)
	if current != "plan" || len(modes) != 2 || modes[0].ID != "plan" || modes[0].Name != "Plan" || modes[0].Description != "Read only" {
		t.Fatalf("modes = %#v current=%q", modes, current)
	}

	if err := a.SetMode(context.Background(), id, "code"); err != nil {
		t.Fatal(err)
	}
	requests := remote.configCalls()
	if len(requests) != 1 || requests[0].ValueId.ConfigId != acp.ModeConfigID || requests[0].ValueId.Value != "code" {
		t.Fatalf("config requests = %#v", requests)
	}
	if _, current := a.Modes(id); current != "code" {
		t.Fatalf("mode after it was set = %q", current)
	}
	if err := a.SetMode(context.Background(), id, "unknown"); err == nil {
		t.Fatal("a mode the agent does not offer was set")
	}

	changed := make(chan string, 1)
	a.SetSessionUpdateHandler(func(id string) {
		select {
		case changed <- id:
		default:
		}
	})
	remote.mu.Lock()
	options := cloneOptionsWithCurrent(remote.options, acp.ModeConfigID, "plan")
	remote.mu.Unlock()
	if err := remote.update(context.Background(), acp.SessionId(id), acp.SessionUpdate{ConfigOptionUpdate: &acp.ConfigOptionUpdate{ConfigOptions: options}}); err != nil {
		t.Fatal(err)
	}
	select {
	case <-changed:
	case <-time.After(5 * time.Second):
		t.Fatal("the agent's change of mode was not reported")
	}
	if _, current := a.Modes(id); current != "plan" {
		t.Fatalf("mode after the agent changed it = %q", current)
	}
}

func TestListSessionsFollowsPagination(t *testing.T) {
	remote := &adapterProtocolAgent{}
	a := newAdapterForTest(t, remote)
	sessions, err := a.ListSessions(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if len(sessions) != 2 || sessions[0].ID != "one" || sessions[1].ID != "two" {
		t.Fatalf("sessions = %#v", sessions)
	}
	remote.mu.Lock()
	cursors := append([]string(nil), remote.listCursors...)
	remote.mu.Unlock()
	if len(cursors) != 2 || cursors[0] != "" || cursors[1] != "page-2" {
		t.Fatalf("cursors = %#v", cursors)
	}
}

// Loading a session resumes it and asks for its history from the start.
func TestLoadSessionResumesWithReplay(t *testing.T) {
	remote := &adapterProtocolAgent{}
	a := newAdapterForTest(t, remote)
	if err := a.LoadSession(context.Background(), "existing"); err != nil {
		t.Fatal(err)
	}
	calls := remote.resumeCalls()
	if len(calls) != 1 {
		t.Fatalf("resume calls = %d", len(calls))
	}
	if call := calls[0]; call.SessionId != "existing" || call.Cwd != a.Workspace().RootPath || call.ReplayFrom == nil || call.ReplayFrom.Start == nil {
		t.Fatalf("resume request = %#v", call)
	}
}

func TestLoadSessionStreamReplaysAndCachesHistory(t *testing.T) {
	remote := &adapterProtocolAgent{}
	remote.resumeFn = func(ctx context.Context, req acp.ResumeSessionRequest) (acp.ResumeSessionResponse, error) {
		updates := []acp.SessionUpdate{
			acp.UpdateUserMessageText("question"),
			acp.UpdateUserMessage(acp.ImageBlock("AA==", "image/png")),
			acp.UpdateAgentMessageText("ans"),
			acp.UpdateAgentMessageText("wer"),
			acp.StartToolCall("call-1", "Read file", acp.WithStartKind(acp.ToolKindRead)),
			acp.UpdateToolCall("call-1",
				acp.WithUpdateStatus(acp.ToolCallStatusCompleted),
				acp.WithUpdateContent([]acp.ToolCallContent{acp.ToolContent(acp.TextBlock("contents"))}),
			),
		}
		for _, update := range updates {
			if err := remote.update(ctx, req.SessionId, update); err != nil {
				return acp.ResumeSessionResponse{}, err
			}
		}
		return acp.ResumeSessionResponse{}, nil
	}
	a := newAdapterForTest(t, remote)

	var final []harness.Message
	for snapshot, err := range a.LoadSessionStream(context.Background(), "existing") {
		if err != nil {
			t.Fatal(err)
		}
		final = snapshot
	}
	// The question, the answer, and the tool call with its result.
	if len(final) != 3 || final[0].Role != harness.RoleUser || len(final[0].Content) != 2 ||
		final[0].Content[0].Text != "question" || final[0].Content[1].File == nil ||
		final[0].Content[1].File.Data != "data:image/png;base64,AA==" {
		t.Fatalf("history = %#v", final)
	}
	if final[1].Role != harness.RoleAssistant || len(final[1].Content) != 1 || final[1].Content[0].Text != "answer" {
		t.Fatalf("assistant history = %#v", final[1])
	}
	if len(final[2].Content) != 2 || final[2].Content[0].ToolCall == nil || final[2].Content[1].ToolResult == nil ||
		final[2].Content[1].ToolResult.Content.Text() != "contents" {
		t.Fatalf("tool history = %#v", final[2])
	}
	if version := a.HistoryVersion("existing"); version.MessageCount != len(final) {
		t.Fatalf("history version = %#v, want %d messages", version, len(final))
	}
	for _, err := range a.LoadSessionStream(context.Background(), "existing") {
		if err != nil {
			t.Fatal(err)
		}
	}
	if calls := len(remote.resumeCalls()); calls != 1 {
		t.Fatalf("remote resume calls = %d, want cached replay after the first", calls)
	}
}

func TestLongReplayDoesNotOverflowNotificationQueue(t *testing.T) {
	const messages = 4000
	for _, mode := range []string{"load", "stream", "slow stream"} {
		stream := mode != "load"
		t.Run(mode, func(t *testing.T) {
			remote := &adapterProtocolAgent{}
			remote.resumeFn = func(ctx context.Context, req acp.ResumeSessionRequest) (acp.ResumeSessionResponse, error) {
				for i := range messages {
					chunk := &acp.ContentChunk{Content: acp.TextBlock("question"), MessageId: acp.MessageId(fmt.Sprint(i))}
					update := acp.SessionUpdate{UserMessageChunk: chunk}
					if i%2 == 1 {
						chunk.Content = acp.TextBlock("answer")
						update = acp.SessionUpdate{AgentMessageChunk: chunk}
					}
					if err := remote.update(ctx, req.SessionId, update); err != nil {
						return acp.ResumeSessionResponse{}, err
					}
				}
				return acp.ResumeSessionResponse{}, nil
			}
			a := newAdapterForTest(t, remote)

			if stream {
				for _, err := range a.LoadSessionStream(context.Background(), "long") {
					if err != nil {
						t.Fatal(err)
					}
					// A reader slower than the replay must only see fewer snapshots.
					if mode == "slow stream" {
						time.Sleep(time.Millisecond)
					}
				}
			} else if err := a.LoadSession(context.Background(), "long"); err != nil {
				t.Fatal(err)
			}
			if n := len(a.Messages("long")); n != messages {
				t.Fatalf("loaded %d messages, want %d", n, messages)
			}
		})
	}
}

func TestFailedLoadDoesNotRegisterSession(t *testing.T) {
	remote := &adapterProtocolAgent{}
	remote.resumeFn = func(context.Context, acp.ResumeSessionRequest) (acp.ResumeSessionResponse, error) {
		return acp.ResumeSessionResponse{}, errors.New("unknown session")
	}
	a := newAdapterForTest(t, remote)
	if err := a.LoadSession(context.Background(), "missing"); err == nil {
		t.Fatal("load of an unknown session succeeded")
	}
	if _, err := a.Send(context.Background(), "missing", []harness.Content{{Text: "hi"}}); err == nil {
		t.Fatal("send accepted a session that failed to load")
	}
}

// A session the agent does not have is reported as not found.
func TestLoadOfASessionTheAgentLacksIsNotFound(t *testing.T) {
	remote := &adapterProtocolAgent{}
	remote.resumeFn = func(_ context.Context, req acp.ResumeSessionRequest) (acp.ResumeSessionResponse, error) {
		return acp.ResumeSessionResponse{}, acp.SessionNotFound(req.SessionId)
	}
	a := newAdapterForTest(t, remote)
	if err := a.LoadSession(context.Background(), "lost"); !errors.Is(err, code.ErrSessionNotFound) {
		t.Fatalf("load of a session the agent lacks = %v", err)
	}
}

func TestInitializationRejectsUnsupportedProtocolVersion(t *testing.T) {
	a, err := newPeerForTest(t, acp.ProtocolVersionNumber+1)
	if a != nil {
		_ = a.Close()
	}
	if err == nil {
		t.Fatal("unsupported protocol version was accepted")
	}
}

func TestNewSessionRejectsEmptyRemoteSessionID(t *testing.T) {
	bad := &emptySessionIDAgent{adapterProtocolAgent: &adapterProtocolAgent{}}
	a := newAdapterForTest(t, bad)
	if _, err := a.NewSession(context.Background()); err == nil {
		t.Fatal("empty remote session ID was accepted")
	}
}

type emptySessionIDAgent struct{ *adapterProtocolAgent }

func (*emptySessionIDAgent) NewSession(context.Context, acp.NewSessionRequest) (acp.NewSessionResponse, error) {
	return acp.NewSessionResponse{}, nil
}

type previewAgent struct {
	*adapterProtocolAgent
	initial    chan []acp.InitialSessionConfigOption
	previewErr error
}

func (a *previewAgent) SessionOptions(_ context.Context, p acp.SessionOptionsRequest) (acp.SessionOptionsResponse, error) {
	if p.Cwd == "" || p.SessionId != nil {
		return acp.SessionOptionsResponse{}, errors.New("expected a new session preview")
	}
	return acp.SessionOptionsResponse{
		ConfigOptions: a.options, AvailableCommands: []acp.AvailableCommand{{Name: "preview", Description: "Preview"}},
	}, a.previewErr
}

func (a *previewAgent) NewSession(_ context.Context, p acp.NewSessionRequest) (acp.NewSessionResponse, error) {
	a.initial <- p.ConfigOptions
	options := a.options
	for _, opt := range p.ConfigOptions {
		options = cloneOptionsWithCurrent(options, opt.ConfigId, *opt.ValueId)
	}
	return acp.NewSessionResponse{SessionId: "s", ConfigOptions: options, AvailableCommands: []acp.AvailableCommand{{Name: "actual", Description: "Actual"}}}, nil
}

func TestPreviewBeforeFirstSessionAndApplyDefaultsInSetup(t *testing.T) {
	for _, authRequired := range []bool{false, true} {
		t.Run(fmt.Sprintf("login required=%t", authRequired), func(t *testing.T) {
			remote := &previewAgent{
				adapterProtocolAgent: &adapterProtocolAgent{
					caps: acp.SessionCapabilities{Options: &acp.Capability{}},
					options: []acp.SessionConfigOption{
						selectOptions(acp.SessionConfigOptionCategoryModel, "model-choice", "small", "small", "large"),
						selectOptions(acp.SessionConfigOptionCategoryThoughtLevel, "thinking", "low", "low", "high"),
					},
				},
				initial: make(chan []acp.InitialSessionConfigOption, 1),
			}
			if authRequired {
				remote.previewErr = acp.NewAuthRequired(nil)
			}
			a := newAdapterForTest(t, remote)
			if len(remote.initial) != 0 {
				t.Fatal("preview created a session")
			}
			if !authRequired {
				if models, current := a.Models(""); len(models) != 2 || current != "small" {
					t.Fatalf("preview models=%v, current=%q", models, current)
				}
				if commands := a.Commands(""); len(commands) != 1 || commands[0].Name != "preview" {
					t.Fatalf("preview commands=%v", commands)
				}
			}
			if err := a.SetModel(t.Context(), "", "large"); err != nil {
				t.Fatal(err)
			}
			if err := a.SetEffort(t.Context(), "", "high"); err != nil {
				t.Fatal(err)
			}
			id, err := a.NewSession(t.Context())
			if err != nil {
				t.Fatal(err)
			}
			initial := <-remote.initial
			if authRequired {
				if len(initial) != 0 || len(remote.configCalls()) != 2 {
					t.Fatal("failed preview did not fall back to post-setup configuration")
				}
			} else if len(initial) != 2 || initial[0].ConfigId != "model-choice" || *initial[0].ValueId != "large" ||
				initial[1].ConfigId != "thinking" || *initial[1].ValueId != "high" || len(remote.configCalls()) != 0 {
				t.Fatalf("initial settings=%+v, setters=%d", initial, len(remote.configCalls()))
			}
			if commands := a.Commands(id); len(commands) != 1 || commands[0].Name != "actual" {
				t.Fatalf("session commands=%v", commands)
			}
		})
	}
}

func TestGroupedCategoryConfigAndNewSessionDefaults(t *testing.T) {
	modelCategory := acp.SessionConfigOptionCategoryModel
	models := acp.SessionConfigSelectOptionsGrouped{{
		GroupId: "recommended", Name: "Recommended",
		Options: []acp.SessionConfigSelectOption{{Name: "Small", Value: "small"}, {Name: "Large", Value: "large"}},
	}}
	remote := &adapterProtocolAgent{options: []acp.SessionConfigOption{
		{Select: &acp.SessionConfigOptionSelect{
			ConfigId: "model-choice", Name: "Model", Category: &modelCategory, CurrentValue: "small",
			Options: acp.SessionConfigSelectOptions{Grouped: &models},
		}},
		selectOptions(acp.SessionConfigOptionCategoryThoughtLevel, "thinking", "low", "low", "high"),
	}}
	a := newAdapterForTest(t, remote)
	if err := a.SetModel(context.Background(), "", "large"); err != nil {
		t.Fatal(err)
	}
	if err := a.SetEffort(context.Background(), "", "high"); err != nil {
		t.Fatal(err)
	}
	id, err := a.NewSession(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	available, current := a.Models(id)
	if len(available) != 2 || current != "large" {
		t.Fatalf("models = %#v current=%q", available, current)
	}
	if current, values := a.Effort(id); current != "high" || len(values) != 2 {
		t.Fatalf("effort = %q values=%#v", current, values)
	}
	requests := remote.configCalls()
	if len(requests) != 2 || string(requests[0].ValueId.ConfigId) != "model-choice" || string(requests[1].ValueId.ConfigId) != "thinking" {
		t.Fatalf("config requests = %#v", requests)
	}
}

func TestModelDescriptionIsPreserved(t *testing.T) {
	modelCategory := acp.SessionConfigOptionCategoryModel
	description := "Claude Sonnet 4.6"
	models := acp.SessionConfigSelectOptionsUngrouped{{
		Name: "Default", Value: "default", Description: &description,
	}}
	remote := &adapterProtocolAgent{options: []acp.SessionConfigOption{{
		Select: &acp.SessionConfigOptionSelect{
			ConfigId: "model", Name: "Model", Category: &modelCategory, CurrentValue: "default",
			Options: acp.SessionConfigSelectOptions{Ungrouped: &models},
		},
	}}}
	a := newAdapterForTest(t, remote)
	id, err := a.NewSession(context.Background())
	if err != nil {
		t.Fatal(err)
	}

	available, current := a.Models(id)
	if current != "default" || len(available) != 1 || available[0].Description != description {
		t.Fatalf("models = %#v current=%q", available, current)
	}
}

func TestSessionUpdatesPreserveCommandsMetadataUsageAndProgress(t *testing.T) {
	progress := make(chan string, 1)
	ctx := tool.WithProgressSink(context.Background(), func(_ context.Context, id, text string) { progress <- id + ":" + text })
	turn := &turn{ctx: ctx, cancel: func() {}, events: make(chan *event, 1), done: make(chan struct{})}
	sess := newSessionState("session")
	sess.inflight = turn
	a := &Agent{sessions: map[string]*sessionState{"session": sess}}

	a.SessionUpdate(context.Background(), acp.SessionNotification{SessionId: "session", Update: acp.SessionUpdate{
		AvailableCommandsUpdate: &acp.AvailableCommandsUpdate{AvailableCommands: []acp.AvailableCommand{{
			Name: "review", Description: "Review changes", Input: &acp.AvailableCommandInput{Text: &acp.TextCommandInput{Hint: "focus"}},
		}}},
	}})
	updated := time.Now().UTC().Truncate(time.Second)
	updatedText := updated.Format(time.RFC3339)
	title := "Updated title"
	a.SessionUpdate(context.Background(), acp.SessionNotification{SessionId: "session", Update: acp.SessionUpdate{
		SessionInfoUpdate: &acp.SessionInfoUpdate{Title: acp.PatchSet(title), UpdatedAt: acp.PatchSet(updatedText)},
	}})
	a.SessionUpdate(context.Background(), acp.SessionNotification{SessionId: "session", Update: acp.SessionUpdate{
		UsageUpdate: &acp.UsageUpdate{Used: acp.PatchSet[int64](123), Size: acp.PatchSet[int64](456)},
	}})
	// The first update of a tool call shows the call; what follows while it
	// runs is its progress.
	toolID := acp.ToolCallId("call")
	a.SessionUpdate(context.Background(), acp.SessionNotification{SessionId: "session", Update: acp.UpdateToolCall(
		toolID, acp.WithUpdateTitle("Run"), acp.WithUpdateStatus(acp.ToolCallStatusPending),
	)})
	a.SessionUpdate(context.Background(), acp.SessionNotification{SessionId: "session", Update: acp.UpdateToolCall(
		toolID, acp.WithUpdateStatus(acp.ToolCallStatusInProgress), acp.WithUpdateContent([]acp.ToolCallContent{acp.ToolContent(acp.TextBlock("working"))}),
	)})

	commands := a.Commands("session")
	if len(commands) != 1 || commands[0].Name != "review" || commands[0].InputHint != "focus" {
		t.Fatalf("commands = %#v", commands)
	}
	sess.mu.Lock()
	gotTitle, gotUpdated, usage := sess.title, sess.updatedAt, sess.usage
	sess.mu.Unlock()
	if gotTitle != title || !gotUpdated.Equal(updated) {
		t.Fatalf("metadata = %q %v", gotTitle, gotUpdated)
	}
	if usage.InputTokens != 0 || usage.LastInputTokens != 123 || usage.ContextWindow != 456 {
		t.Fatalf("usage = %#v", usage)
	}
	select {
	case got := <-progress:
		if got != "call:working" {
			t.Fatalf("progress = %q", got)
		}
	case <-time.After(time.Second):
		t.Fatal("tool progress was not reported")
	}
	select {
	case ev := <-turn.events:
		if len(ev.msg.Content) != 1 || ev.msg.Content[0].ToolCall == nil || ev.msg.Content[0].ToolCall.Name != "Run" {
			t.Fatalf("tool call = %#v", ev.msg)
		}
	default:
		t.Fatal("tool call was not shown")
	}
}

func TestSendPreservesMixedInputAndACPStreamState(t *testing.T) {
	requests := make(chan acp.PromptRequest, 1)
	remote := &adapterProtocolAgent{caps: acp.SessionCapabilities{Prompt: &acp.PromptCapabilities{Image: &acp.Capability{}}}}
	remote.promptFn = func(ctx context.Context, req acp.PromptRequest) (acp.TurnResult, error) {
		requests <- req
		toolID := acp.ToolCallId("call-1")
		updates := []acp.SessionUpdate{
			acp.UpdateAgentMessageText("hel"),
			acp.UpdateAgentMessageText("lo"),
			acp.UpdateAgentMessage(acp.ImageBlock("AA==", "image/png")),
			acp.StartToolCall(toolID, "Read file", acp.WithStartKind(acp.ToolKindRead)),
			acp.UpdateToolCall(toolID,
				acp.WithUpdateStatus(acp.ToolCallStatusCompleted),
				acp.WithUpdateContent([]acp.ToolCallContent{acp.ToolContent(acp.TextBlock("contents"))}),
			),
		}
		for _, update := range updates {
			if err := remote.update(ctx, req.SessionId, update); err != nil {
				return acp.TurnResult{}, err
			}
		}
		return acp.TurnResult{
			StopReason: acp.StopReasonEndTurn,
			Usage: &acp.Usage{
				InputTokens: 7, CachedReadTokens: new(int64(2)), OutputTokens: 3, TotalTokens: 12,
			},
		}, nil
	}
	a := newAdapterForTest(t, remote)
	sessionID, err := a.NewSession(context.Background())
	if err != nil {
		t.Fatal(err)
	}

	input := []harness.Content{{
		Text: "describe this",
		File: &harness.File{Name: "pixel.png", Data: "data:image/png;base64,AA=="},
	}}
	stream, err := a.Send(context.Background(), sessionID, input)
	if err != nil {
		t.Fatal(err)
	}
	var streamed string
	for msg, err := range stream {
		if err != nil {
			t.Fatal(err)
		}
		for _, c := range msg.Content {
			streamed += c.Text
		}
	}
	if streamed != "hello" {
		t.Fatalf("streamed text = %q", streamed)
	}

	req := <-requests
	if len(req.Prompt) != 2 || req.Prompt[0].Text == nil || req.Prompt[1].Image == nil {
		t.Fatalf("prompt blocks = %#v, want text followed by image", req.Prompt)
	}
	// The input, the agent's message, and the tool call with its result.
	messages := a.Messages(sessionID)
	if len(messages) != 3 || messages[0].Role != harness.RoleUser || len(messages[0].Content) != 1 || messages[0].Content[0].Text != "describe this" {
		t.Fatalf("messages = %#v", messages)
	}
	if answer := messages[1].Content; len(answer) != 2 || answer[0].Text != "hello" || answer[1].File == nil ||
		answer[1].File.Data != "data:image/png;base64,AA==" {
		t.Fatalf("assistant content = %#v", answer)
	}
	if tools := messages[2].Content; len(tools) != 2 || tools[0].ToolCall == nil || tools[1].ToolResult == nil {
		t.Fatalf("tool content = %#v", tools)
	}
	if usage := a.Usage(sessionID); usage.InputTokens != 9 || usage.CacheReadInputTokens != 2 || usage.OutputTokens != 3 {
		t.Fatalf("usage = %#v", usage)
	}
}

func TestUsageFromACPNormalizesSeparateTokenTypes(t *testing.T) {
	usage := usageFromACP(&acp.Usage{
		InputTokens:       15,
		OutputTokens:      4,
		CachedReadTokens:  new(int64(6)),
		CachedWriteTokens: new(int64(3)),
		ThoughtTokens:     new(int64(4)),
		TotalTokens:       32,
	})
	if usage.InputTokens != 24 ||
		usage.OutputTokens != 8 ||
		usage.ReasoningTokens != 4 ||
		usage.CacheReadInputTokens != 6 ||
		usage.CacheCreationInputTokens != 3 ||
		usage.TotalTokens() != 32 {
		t.Fatalf("usage = %#v", usage)
	}
}

func TestSendSurfacesCancelledStopReasonWithoutRedundantCancel(t *testing.T) {
	for _, taken := range []bool{false, true} {
		name := "before the prompt was taken"
		if taken {
			name = "after the prompt was taken"
		}
		t.Run(name, func(t *testing.T) {
			remote := &adapterProtocolAgent{}
			remote.promptFn = func(ctx context.Context, _ acp.PromptRequest) (acp.TurnResult, error) {
				if taken {
					acp.PromptAccepted(ctx, "")
				}
				return acp.TurnResult{StopReason: acp.StopReasonCancelled}, nil
			}
			a, tap := newTappedAdapterForTest(t, remote)
			sessionID, err := a.NewSession(context.Background())
			if err != nil {
				t.Fatal(err)
			}
			stream, err := a.Send(context.Background(), sessionID, []harness.Content{{Text: "cancelled remotely"}})
			if err != nil {
				t.Fatal(err)
			}
			var streamErr error
			for _, err := range stream {
				streamErr = err
			}
			if !errors.Is(streamErr, context.Canceled) {
				t.Fatalf("stream error = %v, want context.Canceled", streamErr)
			}
			// The agent has read every frame before the request it answers.
			if _, err := a.ListSessions(context.Background()); err != nil {
				t.Fatal(err)
			}
			if cancels := tap.sent(acp.MethodSessionCancel); cancels != 0 {
				t.Fatalf("session/cancel calls = %d, want 0 after a terminal cancelled response", cancels)
			}
		})
	}
}

func cloneOptionsWithCurrent(options []acp.SessionConfigOption, id acp.SessionConfigId, value acp.SessionConfigValueId) []acp.SessionConfigOption {
	result := append([]acp.SessionConfigOption(nil), options...)
	for i, option := range result {
		if option.Select == nil || option.Select.ConfigId != id {
			continue
		}
		copy := *option.Select
		copy.CurrentValue = value
		result[i].Select = &copy
	}
	return result
}
