package pi

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"sync"

	"github.com/adrianliechti/wingman-agent/pkg/acp"
	picli "github.com/adrianliechti/wingman-agent/pkg/external/pi"
)

type Options struct {
	Path string
	Env  []string
	Args []string

	Stderr io.Writer

	SessionsDir string
}

type Agent struct {
	conn acp.ClientConnection
	opts Options

	mu              sync.Mutex
	sessions        map[acp.SessionId]*session
	formElicitation bool
}

var (
	_ acp.Agent                 = (*Agent)(nil)
	_ acp.SessionDeleter        = (*Agent)(nil)
	_ acp.SessionForker         = (*Agent)(nil)
	_ acp.ActiveSessionReloader = (*Agent)(nil)
)

func New(opts Options) *Agent {
	if opts.Path == "" {
		opts.Path = picli.BinPath()
	}
	opts.Env = picli.BuildEnv(opts.Env, "")
	return &Agent{
		opts:     opts,
		sessions: map[acp.SessionId]*session{},
	}
}

func (a *Agent) SetClientConnection(conn acp.ClientConnection) { a.conn = conn }

func (a *Agent) lookup(id acp.SessionId) *session {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.sessions[id]
}

func (a *Agent) Close() error {
	a.mu.Lock()
	sessions := a.sessions
	a.sessions = map[acp.SessionId]*session{}
	a.mu.Unlock()
	for _, s := range sessions {
		s.close()
	}
	return nil
}

func (a *Agent) Initialize(_ context.Context, p acp.InitializeRequest) (acp.InitializeResponse, error) {
	a.mu.Lock()
	a.formElicitation = p.Capabilities != nil && p.Capabilities.Elicitation != nil && p.Capabilities.Elicitation.Form != nil
	a.mu.Unlock()
	return acp.InitializeResponse{
		Info: acp.Implementation{
			Name:    "pi-acp",
			Title:   new("Pi (ACP)"),
			Version: "0.1.0",
		},
		Capabilities: &acp.AgentCapabilities{
			Session: &acp.SessionCapabilities{
				Prompt: &acp.PromptCapabilities{
					Image:           &acp.Capability{},
					EmbeddedContext: &acp.Capability{},
				},
				Options: &acp.Capability{},
				Title:   &acp.Capability{},
				Fork:    a.forkCapability(),
				Delete:  a.deleteCapability(),
			},
		},
	}, nil
}

// ReloadsActiveSessions reports whether resuming an idle session that is
// already active loads it again. Without a sessions directory there is no
// file to load it from, so the session is kept as it is.
func (a *Agent) ReloadsActiveSessions() bool {
	return a.opts.SessionsDir != ""
}

func (a *Agent) forkCapability() *acp.Capability {
	if a.opts.SessionsDir == "" {
		return nil
	}
	return &acp.Capability{}
}

func (a *Agent) deleteCapability() *acp.Capability {
	if a.opts.SessionsDir == "" {
		return nil
	}
	return &acp.Capability{}
}

// DeleteSession is idempotent per the ACP session/delete semantics:
// deleting a session that does not exist (or is already gone) succeeds.
func (a *Agent) DeleteSession(_ context.Context, params acp.DeleteSessionRequest) (acp.DeleteSessionResponse, error) {
	if a.opts.SessionsDir == "" {
		return acp.DeleteSessionResponse{}, acp.NewMethodNotFound(acp.MethodSessionDelete)
	}
	a.disposeSession(params.SessionId)
	if a.opts.SessionsDir != "" {
		if file, ok := findSessionFile(a.opts.SessionsDir, string(params.SessionId)); ok {
			if err := os.Remove(file.Path); err != nil && !errors.Is(err, fs.ErrNotExist) {
				return acp.DeleteSessionResponse{}, err
			}
		}
	}
	return acp.DeleteSessionResponse{}, nil
}

func (a *Agent) Login(context.Context, acp.LoginRequest) (acp.LoginResponse, error) {
	return acp.LoginResponse{}, nil
}

func (a *Agent) Logout(context.Context, acp.LogoutRequest) (acp.LogoutResponse, error) {
	return acp.LogoutResponse{}, nil
}

func (a *Agent) NewSession(ctx context.Context, params acp.NewSessionRequest) (acp.NewSessionResponse, error) {
	cwd, _, err := acp.NormalizeSessionRoots(params.Cwd, nil)
	if err != nil {
		return acp.NewSessionResponse{}, err
	}

	proc, bridge, err := a.spawnSessionProcess(ctx, cwd, nil, params.McpServers)
	if err != nil {
		return acp.NewSessionResponse{}, err
	}

	s, err := a.loadSession(ctx, proc, bridge, cwd, params.McpServers)
	if err != nil {
		return acp.NewSessionResponse{}, err
	}
	s.autoTitle = true
	options, err := s.configure(ctx, params.ConfigOptions)
	if err != nil {
		s.close()
		return acp.NewSessionResponse{}, err
	}
	a.publishSession(ctx, s, bridge)
	a.publishInitialUsage(s)
	return acp.NewSessionResponse{SessionId: s.id, ConfigOptions: options, AvailableCommands: s.commands}, nil
}

func (a *Agent) Prompt(ctx context.Context, params acp.PromptRequest) (acp.TurnResult, error) {
	s := a.lookup(params.SessionId)
	if s == nil {
		return acp.TurnResult{}, acp.SessionNotFound(params.SessionId)
	}
	if err := s.promptMu.Lock(ctx); err != nil {
		return acp.TurnResult{StopReason: acp.StopReasonCancelled}, nil
	}
	defer s.promptMu.Unlock()
	if s.isClosed() {
		return acp.TurnResult{}, acp.SessionNotFound(params.SessionId)
	}
	if ctx.Err() != nil {
		return acp.TurnResult{StopReason: acp.StopReasonCancelled}, nil
	}
	stop, err := s.runTurn(ctx, a.conn, params.Prompt)
	if err != nil {
		return acp.TurnResult{}, err
	}
	return acp.TurnResult{StopReason: stop}, nil
}

func (a *Agent) SetSessionConfigOption(ctx context.Context, params acp.SetSessionConfigOptionRequest) (acp.SetSessionConfigOptionResponse, error) {
	id, _ := params.Target()
	s := a.lookup(id)
	if s == nil {
		return acp.SetSessionConfigOptionResponse{}, acp.SessionNotFound(id)
	}
	result, err := s.setConfig(ctx, params)
	if err == nil && params.ValueId != nil && params.ValueId.ConfigId == modelConfigID {
		s.publishContextUsage(ctx, a.conn)
	}
	return result, err
}

func (s *session) configure(ctx context.Context, initial []acp.InitialSessionConfigOption) ([]acp.SessionConfigOption, error) {
	return acp.ApplyInitialConfig(s.id, initial, s.configOptions(), func(request acp.SetSessionConfigOptionRequest) (acp.SetSessionConfigOptionResponse, error) {
		return s.setConfig(ctx, request)
	})
}

func (s *session) setConfig(ctx context.Context, params acp.SetSessionConfigOptionRequest) (acp.SetSessionConfigOptionResponse, error) {
	v := params.ValueId
	if v == nil {
		return acp.SetSessionConfigOptionResponse{}, acp.NewInvalidParams("expected a value id")
	}
	value := string(v.Value)

	switch string(v.ConfigId) {
	case modelConfigID:
		if findModel(s.models, value) == nil {
			return acp.SetSessionConfigOptionResponse{}, acp.NewInvalidParams("unknown model")
		}
		provider, modelID, ok := strings.Cut(value, "/")
		if !ok {
			return acp.SetSessionConfigOptionResponse{}, acp.NewInvalidParams(fmt.Sprintf("invalid model id %q", value))
		}
		if err := s.proc.setModel(ctx, provider, modelID); err != nil {
			return acp.SetSessionConfigOptionResponse{}, err
		}
		if err := s.refreshConfiguration(ctx); err != nil {
			return acp.SetSessionConfigOptionResponse{}, err
		}

	case effortConfigID:
		s.mu.Lock()
		valid := isThinkingLevel(s.thinkingLevels, value)
		s.mu.Unlock()
		if !valid {
			return acp.SetSessionConfigOptionResponse{}, acp.NewInvalidParams(fmt.Sprintf("unknown thinking level %q", value))
		}
		if err := s.proc.setThinkingLevel(ctx, value); err != nil {
			return acp.SetSessionConfigOptionResponse{}, err
		}
		if err := s.refreshConfiguration(ctx); err != nil {
			return acp.SetSessionConfigOptionResponse{}, err
		}

	default:
		return acp.SetSessionConfigOptionResponse{}, acp.NewInvalidParams(fmt.Sprintf("unknown configId %q", v.ConfigId))
	}

	return acp.SetSessionConfigOptionResponse{ConfigOptions: s.configOptions()}, nil
}

func (a *Agent) CloseSession(_ context.Context, params acp.CloseSessionRequest) (acp.CloseSessionResponse, error) {
	a.disposeSession(params.SessionId)
	return acp.CloseSessionResponse{}, nil
}

func (a *Agent) disposeSession(id acp.SessionId) {
	a.mu.Lock()
	s := a.sessions[id]
	delete(a.sessions, id)
	a.mu.Unlock()
	if s != nil {
		s.close()
	}
}

func (a *Agent) publishSession(ctx context.Context, s *session, bridge *preparedMCPBridge) {
	a.storeSession(s)
	if a.conn != nil {
		for _, name := range bridge.failed {
			_ = acp.Notify(ctx, a.conn, s.id, acp.MCPUnavailable(name))
		}
	}
}

func (a *Agent) storeSession(s *session) {
	a.mu.Lock()
	old := a.sessions[s.id]
	a.sessions[s.id] = s
	a.mu.Unlock()
	if old != nil && old != s {
		old.close()
	}
}

const sessionPageSize = 50

func (a *Agent) ListSessions(_ context.Context, params acp.ListSessionsRequest) (acp.ListSessionsResponse, error) {
	if params.Cwd != nil && !filepath.IsAbs(*params.Cwd) {
		return acp.ListSessionsResponse{}, acp.NewInvalidParams("cwd must be absolute")
	}
	var all []sessionFileInfo
	if a.opts.SessionsDir != "" {
		all = listSessionFiles(a.opts.SessionsDir)
	} else {
		a.mu.Lock()
		for _, s := range a.sessions {
			s.mu.Lock()
			all = append(all, sessionFileInfo{ID: string(s.id), Cwd: s.cwd, Title: s.title})
			s.mu.Unlock()
		}
		a.mu.Unlock()
		slices.SortFunc(all, func(a, b sessionFileInfo) int { return strings.Compare(a.ID, b.ID) })
	}
	if params.Cwd != nil && *params.Cwd != "" {
		// pi records its own symlink-resolved cwd (e.g. /private/var vs
		// /var on macOS), so compare canonical forms.
		want := canonicalPath(*params.Cwd)
		filtered := all[:0]
		for _, s := range all {
			if canonicalPath(s.Cwd) == want {
				filtered = append(filtered, s)
			}
		}
		all = filtered
	}

	offset := 0
	if params.Cursor != nil {
		n, err := strconv.Atoi(*params.Cursor)
		if err != nil || n <= 0 || n > len(all) {
			return acp.ListSessionsResponse{}, acp.NewInvalidParams("invalid session list cursor")
		}
		offset = n
	}
	if offset > len(all) {
		offset = len(all)
	}
	end := min(offset+sessionPageSize, len(all))

	sessions := make([]acp.SessionInfo, 0, end-offset)
	for _, s := range all[offset:end] {
		info := acp.SessionInfo{SessionId: acp.SessionId(s.ID), Cwd: s.Cwd}
		if s.Title != "" {
			title := s.Title
			info.Title = &title
		}
		if s.UpdatedAt != "" {
			updated := s.UpdatedAt
			info.UpdatedAt = &updated
		}
		sessions = append(sessions, info)
	}

	var nextCursor *string
	if end < len(all) {
		c := strconv.Itoa(end)
		nextCursor = &c
	}

	return acp.ListSessionsResponse{Sessions: sessions, NextCursor: nextCursor}, nil
}

// ResumeSession attaches to a live session, or starts Pi on the session's
// file. With ReplayFrom it reports the history before it returns.
func (a *Agent) ResumeSession(ctx context.Context, params acp.ResumeSessionRequest) (acp.ResumeSessionResponse, error) {
	replay := params.ReplayFrom != nil
	cwd, _, err := acp.NormalizeSessionRoots(params.Cwd, nil)
	if err != nil {
		return acp.ResumeSessionResponse{}, err
	}
	if err := acp.ValidateMCPServers(params.McpServers, acp.McpCapabilities{}); err != nil {
		return acp.ResumeSessionResponse{}, err
	}
	if s := a.lookup(params.SessionId); s != nil && !s.isClosed() && s.cwd == cwd && (len(params.McpServers) == 0 && len(s.servers) == 0 || reflect.DeepEqual(s.servers, params.McpServers)) {
		options, err := s.configure(ctx, params.ConfigOptions)
		if err != nil {
			return acp.ResumeSessionResponse{}, err
		}
		if err := a.restoreUpdates(ctx, s, replay); err != nil {
			return acp.ResumeSessionResponse{}, err
		}
		return acp.ResumeSessionResponse{ConfigOptions: options, AvailableCommands: s.commands}, nil
	}
	if a.opts.SessionsDir == "" {
		return acp.ResumeSessionResponse{}, acp.SessionNotFound(params.SessionId)
	}
	file, ok := findSessionFile(a.opts.SessionsDir, string(params.SessionId))
	if !ok {
		return acp.ResumeSessionResponse{}, acp.SessionNotFound(params.SessionId)
	}

	proc, bridge, err := a.spawnSessionProcess(ctx, cwd, append([]string{"--session", file.Path}, a.storedOptions(file.Path)...), params.McpServers)
	if err != nil {
		return acp.ResumeSessionResponse{}, err
	}

	s, err := a.loadSession(ctx, proc, bridge, cwd, params.McpServers)
	if err != nil {
		return acp.ResumeSessionResponse{}, err
	}
	if s.id != params.SessionId {
		s.close()
		return acp.ResumeSessionResponse{}, acp.SessionNotFound(params.SessionId)
	}
	options, err := s.configure(ctx, params.ConfigOptions)
	if err != nil {
		s.close()
		return acp.ResumeSessionResponse{}, err
	}
	if err := a.restoreUpdates(ctx, s, replay); err != nil {
		s.close()
		return acp.ResumeSessionResponse{}, err
	}
	a.publishSession(ctx, s, bridge)
	if u := s.titleUpdate(s.restoreTitle(file.Path), false); u != nil {
		_ = acp.Notify(ctx, a.conn, s.id, *u)
	}
	s.publishContextUsage(ctx, a.conn)

	return acp.ResumeSessionResponse{ConfigOptions: options, AvailableCommands: s.commands}, nil
}

func (a *Agent) restoreUpdates(ctx context.Context, s *session, replay bool) error {
	if !replay {
		return nil
	}
	data, err := s.proc.getMessages(ctx)
	if err != nil {
		return err
	}
	var sendErr error
	replayMessages(func(update acp.SessionUpdate) {
		if sendErr == nil {
			sendErr = acp.Notify(ctx, a.conn, s.id, update)
		}
	}, data, s.cwd, s.id)
	return sendErr
}

func (a *Agent) publishInitialUsage(s *session) {
	if a.conn == nil {
		return
	}
	// Asynchronous so it normally follows the response that tells the client the session id.
	go func() {
		if a.lookup(s.id) == s {
			s.publishContextUsage(context.Background(), a.conn)
		}
	}()
}

func (a *Agent) spawnSessionProcess(ctx context.Context, cwd string, extraArgs []string, servers []acp.McpServer) (*process, *preparedMCPBridge, error) {
	bridge, err := prepareMCPBridge(cwd, a.opts.Env, servers)
	if err != nil {
		return nil, nil, err
	}

	args := append([]string(nil), a.opts.Args...)
	args = append(args, extraArgs...)
	args = append(args, bridge.args...)
	proc, err := spawn(spawnOptions{Path: a.opts.Path, Dir: cwd, Env: bridge.env, Args: args, Stderr: a.opts.Stderr})
	if err != nil {
		bridge.cleanup()
		return nil, nil, err
	}
	if err := bridge.waitReady(ctx, proc); err != nil {
		proc.dispose()
		bridge.cleanup()
		return nil, nil, err
	}
	return proc, bridge, nil
}

func (a *Agent) ForkSession(ctx context.Context, params acp.ForkSessionRequest) (acp.ForkSessionResponse, error) {
	if a.opts.SessionsDir == "" {
		return acp.ForkSessionResponse{}, acp.NewMethodNotFound(acp.MethodSessionFork)
	}
	cwd, _, err := acp.NormalizeSessionRoots(params.Cwd, nil)
	if err != nil {
		return acp.ForkSessionResponse{}, err
	}
	servers := params.McpServers
	if err := acp.ValidateMCPServers(servers, acp.McpCapabilities{}); err != nil {
		return acp.ForkSessionResponse{}, err
	}
	file, ok := findSessionFile(a.opts.SessionsDir, string(params.SessionId))
	if !ok {
		return a.forkUnpersistedSession(ctx, params.SessionId, cwd, servers, params.ConfigOptions)
	}

	proc, bridge, err := a.spawnSessionProcess(ctx, cwd, append([]string{"--session", file.Path}, a.storedOptions(file.Path)...), servers)
	if err != nil {
		return acp.ForkSessionResponse{}, err
	}
	fail := func(err error) (acp.ForkSessionResponse, error) {
		proc.dispose()
		bridge.cleanup()
		return acp.ForkSessionResponse{}, err
	}

	if err := bridge.resetReady(); err != nil {
		return fail(err)
	}
	cloneData, err := proc.clone(ctx)
	if err != nil {
		return fail(err)
	}
	if err := bridge.waitReady(ctx, proc); err != nil {
		return fail(err)
	}
	var cloneResult struct {
		Cancelled bool `json:"cancelled"`
	}
	if json.Unmarshal(cloneData, &cloneResult) != nil {
		return fail(errors.New("pi clone returned an invalid response"))
	}
	if cloneResult.Cancelled {
		return fail(errors.New("pi clone was cancelled"))
	}

	s, err := a.loadSession(ctx, proc, bridge, cwd, servers)
	if err != nil {
		return acp.ForkSessionResponse{}, err
	}
	if s.id == params.SessionId {
		s.close()
		return acp.ForkSessionResponse{}, fmt.Errorf("pi clone returned its source session id")
	}
	options, err := s.configure(ctx, params.ConfigOptions)
	if err != nil {
		s.close()
		return acp.ForkSessionResponse{}, err
	}
	a.publishSession(ctx, s, bridge)
	a.publishInitialUsage(s)
	return acp.ForkSessionResponse{SessionId: s.id, ConfigOptions: options, AvailableCommands: s.commands}, nil
}

// Pi does not create a session file until the first assistant message. An empty
// live session can still be forked by starting one with the same configuration.
func (a *Agent) forkUnpersistedSession(ctx context.Context, id acp.SessionId, cwd string, servers []acp.McpServer, initial []acp.InitialSessionConfigOption) (acp.ForkSessionResponse, error) {
	source := a.lookup(id)
	if source == nil || source.isClosed() {
		return acp.ForkSessionResponse{}, acp.SessionNotFound(id)
	}
	if err := source.promptMu.Lock(ctx); err != nil {
		return acp.ForkSessionResponse{}, err
	}
	data, err := source.proc.getMessages(ctx)
	source.mu.Lock()
	model, thinking := source.currentModel, source.thinking
	source.mu.Unlock()
	source.promptMu.Unlock()
	if err != nil {
		return acp.ForkSessionResponse{}, err
	}
	var history struct {
		Messages []json.RawMessage `json:"messages"`
	}
	if json.Unmarshal(data, &history) != nil || history.Messages == nil || len(history.Messages) != 0 {
		return acp.ForkSessionResponse{}, fmt.Errorf("session %s has unpersisted history; wait for its turn to finish before forking", id)
	}
	created, err := a.NewSession(ctx, acp.NewSessionRequest{Cwd: cwd, McpServers: servers})
	if err != nil {
		return acp.ForkSessionResponse{}, err
	}
	s := a.lookup(created.SessionId)
	if provider, modelID, ok := strings.Cut(model, "/"); ok {
		err = s.proc.setModel(ctx, provider, modelID)
	}
	if err == nil && thinking != "" {
		err = s.proc.setThinkingLevel(ctx, thinking)
	}
	if err == nil {
		err = s.refreshConfiguration(ctx)
	}
	if err != nil {
		a.disposeSession(s.id)
		return acp.ForkSessionResponse{}, err
	}
	options, err := s.configure(ctx, initial)
	if err != nil {
		a.disposeSession(s.id)
		return acp.ForkSessionResponse{}, err
	}
	return acp.ForkSessionResponse{SessionId: s.id, ConfigOptions: options, AvailableCommands: s.commands}, nil
}
