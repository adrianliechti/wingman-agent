package server

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log/slog"
	"maps"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/google/uuid"

	"github.com/adrianliechti/wingman-agent/internal/feature"
	"github.com/adrianliechti/wingman-agent/internal/hostenv"
	"github.com/adrianliechti/wingman-agent/pkg/acp"
	"github.com/adrianliechti/wingman-agent/pkg/code"
	"github.com/adrianliechti/wingman-agent/pkg/code/agent"
	"github.com/adrianliechti/wingman-agent/pkg/harness"
	"github.com/adrianliechti/wingman-agent/pkg/harness/tool"
	"github.com/adrianliechti/wingman-agent/pkg/mcp"
	"github.com/adrianliechti/wingman-agent/pkg/session"
	"github.com/adrianliechti/wingman-agent/pkg/vfs"
)

func Run(ctx context.Context, in io.Reader, out io.Writer) error {
	cfg, err := agent.DefaultConfig()
	if err != nil {
		return err
	}
	return RunWithConfig(ctx, cfg, in, out)
}

// RunWithConfig serves agents with the settings of cfg and shuts down its
// telemetry at the end.
func RunWithConfig(ctx context.Context, cfg agent.Config, in io.Reader, out io.Writer) error {
	defer func() {
		shutdownCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		_ = cfg.Telemetry.Shutdown(shutdownCtx)
		cancel()
	}()
	if cfg.FileSystem() == nil {
		return errors.New("shell interpreter must provide a filesystem")
	}
	s := &Server{
		config:      cfg,
		sessions:    map[acp.SessionId]*sessionEntry{},
		sessionDirs: map[acp.SessionId]string{},
		workspaces:  map[string]*workspaceEntry{},
	}
	writer := acp.NewConnectionWriter(out, 0)
	defer writer.Close()
	conn := acp.NewAgentConnection(s, writer, in)
	conn.SetLogger(slog.Default())

	select {
	case <-s.conn.Done():
	case <-writer.Done():
	case <-ctx.Done():
	}

	s.close()
	return writer.Err()
}

// Stdio MCP servers are part of the protocol's baseline; HTTP is the one
// remote transport this agent adds.
var serverMCPCapabilities = acp.McpCapabilities{Http: &acp.Capability{}}

var (
	_ acp.Agent          = (*Server)(nil)
	_ acp.SessionDeleter = (*Server)(nil)
	_ acp.SessionForker  = (*Server)(nil)
)

type Server struct {
	conn   acp.ClientConnection
	config agent.Config

	mu          sync.Mutex
	sessions    map[acp.SessionId]*sessionEntry
	sessionDirs map[acp.SessionId]string
	workspaces  map[string]*workspaceEntry
	closing     bool

	// workspaceRefs lets close wait until every workspace has been released.
	workspaceRefs sync.WaitGroup

	formElicitation atomic.Bool
}

func (s *Server) close() {
	s.mu.Lock()
	s.closing = true
	sessionIDs := slices.Collect(maps.Keys(s.sessions))
	s.mu.Unlock()
	for _, id := range sessionIDs {
		_, _ = s.CloseSession(context.Background(), acp.CloseSessionRequest{SessionId: id})
	}
	s.workspaceRefs.Wait()
}

type sessionEntry struct {
	id         acp.SessionId
	agent      *agent.Agent
	workspace  *workspaceEntry
	cancel     context.CancelFunc
	promptDone chan struct{}
	closing    bool
	lastTitle  string

	// tasks delivers background results to the model for the lifetime of this
	// entry. Whoever removes the entry stops it.
	tasks *taskPump

	callsMu   sync.Mutex
	openCalls map[acp.ToolCallId]struct{}
}

// track records the unfinished tool calls the client shows, so a permission request can attach to its call.
func (e *sessionEntry) track(u acp.SessionUpdate) {
	e.callsMu.Lock()
	defer e.callsMu.Unlock()
	switch {
	case u.ToolCall != nil:
		if e.openCalls == nil {
			e.openCalls = map[acp.ToolCallId]struct{}{}
		}
		e.openCalls[u.ToolCall.ToolCallId] = struct{}{}
	case u.ToolCallUpdate != nil:
		if status, ok := u.ToolCallUpdate.Status.Value(); ok && (status == acp.ToolCallStatusCompleted || status == acp.ToolCallStatusFailed) {
			delete(e.openCalls, u.ToolCallUpdate.ToolCallId)
		}
	}
}

func (e *sessionEntry) resetCalls() {
	e.callsMu.Lock()
	e.openCalls = nil
	e.callsMu.Unlock()
}

func (e *sessionEntry) shown(id acp.ToolCallId) bool {
	e.callsMu.Lock()
	defer e.callsMu.Unlock()
	_, ok := e.openCalls[id]
	return ok
}

type workspaceEntry struct {
	ws         *code.Workspace
	agent      *agent.Agent
	key        string
	refs       int
	ready      chan struct{}
	missingMCP []string
}

func (s *Server) Initialize(_ context.Context, params acp.InitializeRequest) (acp.InitializeResponse, error) {
	var elicitation *acp.ElicitationCapabilities
	if params.Capabilities != nil {
		elicitation = params.Capabilities.Elicitation
	}
	s.formElicitation.Store(elicitation != nil && elicitation.Form != nil)
	mcpCapabilities := serverMCPCapabilities
	return acp.InitializeResponse{
		ProtocolVersion: acp.ProtocolVersionNumber,
		Info: acp.Implementation{
			Name:    "wingman-agent",
			Title:   new("Wingman Agent"),
			Version: "0.1.0",
		},
		Capabilities: &acp.AgentCapabilities{
			Session: &acp.SessionCapabilities{
				Prompt: &acp.PromptCapabilities{
					Image:           &acp.Capability{},
					EmbeddedContext: &acp.Capability{},
				},
				Mcp:    &mcpCapabilities,
				Delete: &acp.Capability{},
				Fork:   &acp.Capability{},
			},
		},
	}, nil
}

func (s *Server) Login(_ context.Context, _ acp.LoginRequest) (acp.LoginResponse, error) {
	return acp.LoginResponse{}, nil
}

func (s *Server) Logout(_ context.Context, _ acp.LogoutRequest) (acp.LogoutResponse, error) {
	return acp.LogoutResponse{}, nil
}

func (s *Server) Elicit(ctx context.Context, req tool.ElicitRequest) (tool.ElicitResult, error) {
	if err := ctx.Err(); err != nil {
		return tool.ElicitResult{Action: tool.ElicitCancel}, err
	}
	if result, handled := s.environmentElicitation(req); handled {
		return result, nil
	}
	if s.conn == nil || !s.formElicitation.Load() || code.SessionIDFromContext(ctx) == "" {
		return elicitationFallback(req), nil
	}

	schema, err := elicitationSchema(req)
	if err != nil {
		return tool.ElicitResult{Action: tool.ElicitCancel}, err
	}
	params := acp.CreateElicitationRequest{Form: &acp.CreateElicitationForm{
		RequestedSchema: schema, Message: req.Message,
		Session: &acp.ElicitationSessionScope{SessionId: acp.SessionId(code.SessionIDFromContext(ctx))},
	}}
	if params.Form.Message == "" {
		params.Form.Message = "Additional input is needed."
	}
	response, err := acp.Call(ctx, func() (acp.CreateElicitationResponse, error) {
		return s.conn.CreateElicitation(ctx, params)
	})
	if err != nil {
		// The client advertised form support, so an RPC failure is not evidence
		// that the user accepted the schema defaults. Treat it as cancellation;
		// only clients without the capability use the compatibility fallback.
		slog.Debug("ACP form elicitation failed; cancelling", "err", err)
		if ctx.Err() != nil {
			return tool.ElicitResult{Action: tool.ElicitCancel}, ctx.Err()
		}
		return tool.ElicitResult{Action: tool.ElicitCancel}, nil
	}
	switch {
	case response.Accept != nil:
		return elicitationAnswers(req, jsonObject(response.Accept.Content)), nil
	case response.Decline != nil:
		return tool.ElicitResult{Action: tool.ElicitDecline}, nil
	default:
		return tool.ElicitResult{Action: tool.ElicitCancel}, nil
	}
}

func (s *Server) environmentElicitation(req tool.ElicitRequest) (tool.ElicitResult, bool) {
	if !vfs.IsHost(s.config.FileSystem()) {
		return tool.ElicitResult{}, false
	}
	switch feature.Value("ELICITATION") {
	case "cancel":
		return tool.ElicitResult{Action: tool.ElicitCancel}, true
	case "accept":
		content := make(map[string]any)
		for _, field := range req.Fields {
			switch {
			case field.Default != nil:
				content[field.Name] = field.Default
			case field.Type == "boolean" && !field.Multiple:
				content[field.Name] = true
			case field.Required:
				return tool.ElicitResult{Action: tool.ElicitCancel}, true
			}
		}
		return tool.ElicitResult{Action: tool.ElicitAccept, Content: content}, true
	default:
		return tool.ElicitResult{}, false
	}
}

func elicitationFallback(req tool.ElicitRequest) tool.ElicitResult {
	content := make(map[string]any)
	for _, field := range req.Fields {
		if field.Default != nil {
			content[field.Name] = field.Default
			continue
		}
		if field.Required {
			return tool.ElicitResult{Action: tool.ElicitCancel}
		}
	}
	return tool.ElicitResult{Action: tool.ElicitAccept, Content: content}
}

func elicitationSchema(req tool.ElicitRequest) (acp.ElicitationSchema, error) {
	companions := customAnswerFields(req)
	properties := make(map[string]any, len(req.Fields)+len(companions))
	var required []string
	for _, field := range req.Fields {
		property := map[string]any{}
		fieldType := field.Type
		if fieldType == "" {
			fieldType = "string"
		}
		if field.Multiple {
			property["type"] = "array"
			items := map[string]any{"type": fieldType}
			addElicitationEnum(items, "anyOf", field)
			property["items"] = items
		} else {
			property["type"] = fieldType
			addElicitationEnum(property, "oneOf", field)
		}
		if field.Title != "" {
			property["title"] = field.Title
		}
		if field.Description != "" && property["description"] == nil {
			property["description"] = field.Description
		}
		if field.Default != nil {
			property["default"] = field.Default
		}
		if field.CustomAnswerFor != "" {
			property["_meta"] = map[string]any{acp.MetaKey("customAnswerFor"): field.CustomAnswerFor}
		} else if choices := elicitationChoices(field); len(choices) > 0 && !field.Multiple && !field.Strict {
			// A form has no open choice, so the description lists the answers.
			// Clients that know this can offer them next to a text field.
			property["_meta"] = map[string]any{acp.MetaKey("suggestions"): map[string]any{"description": field.Description, "options": choices}}
		}
		properties[field.Name] = property
		if companion, ok := companions[field.Name]; ok {
			properties[companion] = map[string]any{"type": "string", "title": "Other (" + field.Name + ")", "description": "Enter an additional answer."}
		} else if field.Required {
			required = append(required, field.Name)
		}
	}

	fields, err := elicitationProperties(properties)
	if err != nil {
		return acp.ElicitationSchema{}, err
	}
	return acp.ElicitationSchema{Type: acp.ElicitationSchemaTypeObject, Properties: fields, Required: required}, nil
}

// elicitationProperties gives the form fields, which are built as plain JSON
// Schema objects, the typed shape of the protocol.
func elicitationProperties(fields map[string]any) (map[string]acp.ElicitationPropertySchema, error) {
	data, err := json.Marshal(fields)
	if err != nil {
		return nil, fmt.Errorf("encode elicitation fields: %w", err)
	}
	var properties map[string]acp.ElicitationPropertySchema
	if err := json.Unmarshal(data, &properties); err != nil {
		return nil, fmt.Errorf("invalid elicitation fields: %w", err)
	}
	return properties, nil
}

// jsonObject reads a value as a JSON object. Numbers stay json.Number, so an
// integer answer is not rounded on its way to the tool that asked.
func jsonObject(value any) map[string]any {
	data, err := json.Marshal(value)
	if err != nil {
		return nil
	}
	var fields map[string]any
	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.UseNumber()
	if decoder.Decode(&fields) != nil {
		return nil
	}
	return fields
}

// ACP multi-select items are a closed set. Present a separate text field
// for additional answers and fold it back into the tool's array on acceptance.
func customAnswerFields(req tool.ElicitRequest) map[string]string {
	used := make(map[string]bool)
	for _, field := range req.Fields {
		used[field.Name] = true
	}
	companions := make(map[string]string)
	for _, field := range req.Fields {
		if field.Multiple && !field.Strict && len(field.Enum) > 0 {
			name := field.Name + "_custom"
			for used[name] {
				name += "_"
			}
			used[name] = true
			companions[field.Name] = name
		}
	}
	return companions
}

func elicitationAnswers(req tool.ElicitRequest, content map[string]any) tool.ElicitResult {
	for name, companion := range customAnswerFields(req) {
		custom, _ := content[companion].(string)
		delete(content, companion)
		if custom != "" {
			selected, _ := content[name].([]any)
			content[name] = append(selected, custom)
		}
	}
	for _, field := range req.Fields {
		if field.Required && content[field.Name] == nil {
			return tool.ElicitResult{Action: tool.ElicitCancel}
		}
	}
	return tool.ElicitResult{Action: tool.ElicitAccept, Content: content}
}

// elicitationChoices lists the answers of a field with their descriptions.
func elicitationChoices(field tool.ElicitField) []map[string]any {
	var choices []map[string]any
	for i, value := range field.Enum {
		choice := map[string]any{"const": value, "title": value}
		if i < len(field.EnumDescriptions) && field.EnumDescriptions[i] != "" {
			choice["description"] = field.EnumDescriptions[i]
		}
		choices = append(choices, choice)
	}
	return choices
}

func addElicitationEnum(schema map[string]any, describedKey string, field tool.ElicitField) {
	if len(field.Enum) == 0 {
		return
	}
	choices := elicitationChoices(field)
	if !field.Multiple && !field.Strict {
		var suggestions []string
		for _, choice := range choices {
			suggestion := choice["const"].(string)
			if description, ok := choice["description"].(string); ok {
				suggestion += " (" + description + ")"
			}
			suggestions = append(suggestions, suggestion)
		}
		schema["description"] = strings.TrimSpace(field.Description + " Suggested answers: " + strings.Join(suggestions, ", ") + ".")
	} else if len(field.EnumDescriptions) > 0 {
		if field.Multiple {
			delete(schema, "type")
		}
		schema[describedKey] = choices
	} else {
		schema["enum"] = field.Enum
	}
}

func (s *Server) Confirm(ctx context.Context, message string) (bool, error) {
	if s.conn == nil {
		return false, nil
	}
	sid := acp.SessionId(code.SessionIDFromContext(ctx))
	if sid == "" {
		return false, nil
	}

	id := acp.ToolCallId(tool.CallID(ctx))
	s.mu.Lock()
	sess := s.sessions[sid]
	s.mu.Unlock()
	if id != "" && sess != nil && sess.shown(id) {
		return s.requestPermission(ctx, sid, message, acp.ToolCallUpdate{ToolCallId: id})
	}

	// Calls the client was never shown, such as a subagent's, get a card of their own.
	id = acp.ToolCallId("permission-" + uuid.NewString())
	start := acp.StartToolCall(
		id,
		message,
		acp.WithStartKind(acp.ToolKindOther),
		acp.WithStartStatus(acp.ToolCallStatusPending),
	)
	if err := acp.Notify(ctx, s.conn, sid, start); err != nil {
		return false, err
	}
	allowed, err := s.requestPermission(ctx, sid, message, acp.ToolCallUpdate{
		ToolCallId: id,
		Title:      acp.PatchSet(message),
		Kind:       acp.PatchSet(acp.ToolKindOther),
	})
	if err != nil {
		s.finishPermissionToolCall(ctx, sid, id, acp.ToolCallStatusFailed)
		return false, err
	}
	status := acp.ToolCallStatusFailed
	if allowed {
		status = acp.ToolCallStatusCompleted
	}
	if err := s.finishPermissionToolCall(ctx, sid, id, status); err != nil {
		return false, err
	}
	return allowed, nil
}

func (s *Server) requestPermission(ctx context.Context, sid acp.SessionId, message string, subject acp.ToolCallUpdate) (bool, error) {
	const allow = acp.PermissionOptionId("allow")
	response, err := acp.Call(ctx, func() (acp.RequestPermissionResponse, error) {
		return s.conn.RequestPermission(ctx, acp.RequestPermissionRequest{
			SessionId: sid,
			Title:     message,
			Subject:   acp.ToolCallSubject(subject),
			Options: []acp.PermissionOption{
				{Kind: acp.PermissionOptionKindAllowOnce, Name: "Allow", OptionId: allow},
				{Kind: acp.PermissionOptionKindRejectOnce, Name: "Reject", OptionId: "reject"},
			},
		})
	})
	if err != nil {
		return false, err
	}
	return response.Outcome.Selected != nil && response.Outcome.Selected.OptionId == allow, nil
}

func (s *Server) finishPermissionToolCall(ctx context.Context, sid acp.SessionId, id acp.ToolCallId, status acp.ToolCallStatus) error {
	// Finish an announced lifecycle even if the permission request consumed the
	// caller's deadline. Keep this cleanup bounded in case the client is gone.
	finishCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 2*time.Second)
	defer cancel()
	return acp.Notify(finishCtx, s.conn, sid, acp.UpdateToolCall(id, acp.WithUpdateStatus(status)))
}

func (s *Server) NewSession(ctx context.Context, params acp.NewSessionRequest) (acp.NewSessionResponse, error) {
	cwd, err := s.normalizeCwd(params.Cwd)
	if err != nil {
		return acp.NewSessionResponse{}, err
	}
	w, err := s.acquireWorkspace(ctx, cwd, params.McpServers)
	if err != nil {
		return acp.NewSessionResponse{}, err
	}

	sid, err := w.agent.NewSession(ctx)
	if err != nil {
		s.releaseWorkspace(w)
		return acp.NewSessionResponse{}, err
	}
	acpSid := acp.SessionId(sid)
	if err := s.registerSession(acpSid, w); err != nil {
		s.releaseWorkspace(w)
		return acp.NewSessionResponse{}, err
	}

	s.pushWorkspaceUpdates(ctx, acpSid, w)
	return acp.NewSessionResponse{
		SessionId:     acpSid,
		ConfigOptions: sessionConfigOptions(w.agent, sid),
	}, nil
}

func (s *Server) acquireWorkspace(ctx context.Context, cwd string, requestedServers []acp.McpServer) (*workspaceEntry, error) {
	requested, err := requestedMCPConfig(requestedServers)
	if err != nil {
		return nil, err
	}
	fsys := s.config.FileSystem()
	if !hostenv.CanExecute(fsys) {
		for _, server := range requested {
			if server.Command != "" {
				return nil, acp.NewInvalidParams("stdio MCP servers require native process support")
			}
		}
	}
	key := workspaceKey(cwd, requested)

	s.mu.Lock()
	if s.closing || ctx.Err() != nil {
		s.mu.Unlock()
		return nil, errors.New("ACP connection is closing")
	}
	s.workspaceRefs.Add(1)
	if w, ok := s.workspaces[key]; ok {
		w.refs++
		s.mu.Unlock()
		return s.awaitWorkspace(ctx, w)
	}
	s.mu.Unlock()

	ws, err := code.NewWorkspace(fsys, cwd)
	if err != nil {
		s.workspaceRefs.Done()
		return nil, err
	}
	if len(requested) > 0 {
		maps.Copy(ws.MCP.Servers, requested)
		for name := range requested {
			delete(ws.MCP.TrustRequired, name)
			ws.MCP.Release(name) // the client asks for it, whatever the user disabled here
		}
	}
	wa := agent.New(ws, s.config, s)

	s.mu.Lock()
	if s.closing || ctx.Err() != nil {
		s.mu.Unlock()
		_ = wa.Close()
		ws.Close()
		s.workspaceRefs.Done()
		return nil, errors.New("ACP connection is closing")
	}
	if existing, ok := s.workspaces[key]; ok {

		existing.refs++
		s.mu.Unlock()
		_ = wa.Close()
		ws.Close()
		return s.awaitWorkspace(ctx, existing)
	}
	w := &workspaceEntry{ws: ws, agent: wa, key: key, refs: 1, ready: make(chan struct{})}
	s.workspaces[key] = w
	s.mu.Unlock()

	ws.WarmUp()
	mcpCtx, cancelMCP := context.WithTimeout(context.WithoutCancel(ctx), 30*time.Second)
	if err := ws.InitMCP(mcpCtx); err != nil {
		// A transport error disables only the unavailable servers. Invalid
		// definitions were already rejected before starting the workspace.
		if ws.MCP != nil {
			w.missingMCP = missingRequestedMCPServers(requested, ws.MCP.Sessions())
		}
		slog.Warn("workspace MCP initialization incomplete", "cwd", cwd, "missing", w.missingMCP)
	}
	cancelMCP()
	modelCtx, cancelModels := context.WithTimeout(context.WithoutCancel(ctx), 30*time.Second)
	wa.FetchModels(modelCtx)
	cancelModels()
	close(w.ready)
	return s.awaitWorkspace(ctx, w)
}

func requestedMCPConfig(servers []acp.McpServer) (map[string]mcp.ServerConfig, error) {
	if err := acp.ValidateMCPServers(servers, serverMCPCapabilities); err != nil {
		return nil, err
	}
	result := make(map[string]mcp.ServerConfig, len(servers))
	for _, server := range servers {
		switch {
		case server.Stdio != nil:
			stdio := server.Stdio
			env := make(map[string]string, len(stdio.Env))
			for _, item := range stdio.Env {
				env[item.Name] = item.Value
			}
			result[stdio.Name] = mcp.ServerConfig{
				Command: stdio.Command,
				Args:    append([]string(nil), stdio.Args...),
				Env:     env,
			}
		case server.Http != nil:
			result[server.Http.Name] = mcp.ServerConfig{
				Transport: "streamable-http",
				URL:       server.Http.Url,
				Headers:   headerMap(server.Http.Headers),
			}
		}
	}
	return result, nil
}

func headerMap(headers []acp.HttpHeader) map[string]string {
	m := make(map[string]string, len(headers))
	for _, h := range headers {
		m[h.Name] = h.Value
	}
	return m
}

func workspaceKey(cwd string, requested map[string]mcp.ServerConfig) string {
	if len(requested) == 0 {
		return cwd
	}
	data, _ := json.Marshal(requested)
	sum := sha256.Sum256(data)
	return fmt.Sprintf("%s\x00%x", cwd, sum)
}

func (s *Server) awaitWorkspace(ctx context.Context, w *workspaceEntry) (*workspaceEntry, error) {
	select {
	case <-w.ready:
		return w, nil
	case <-ctx.Done():
		s.releaseWorkspace(w)
		return nil, ctx.Err()
	}
}

func missingRequestedMCPServers[T any](requested map[string]mcp.ServerConfig, connected map[string]T) []string {
	var missing []string
	for _, name := range slices.Sorted(maps.Keys(requested)) {
		if _, ok := connected[name]; !ok {
			missing = append(missing, name)
		}
	}
	return missing
}

func (s *Server) releaseWorkspace(w *workspaceEntry) {
	defer s.workspaceRefs.Done()
	s.mu.Lock()
	w.refs--
	if w.refs > 0 {
		s.mu.Unlock()
		return
	}
	delete(s.workspaces, w.key)
	s.mu.Unlock()
	_ = w.agent.Close()
	w.ws.Close()
}

func (s *Server) registerSession(id acp.SessionId, w *workspaceEntry) error {
	s.mu.Lock()
	if s.closing {
		s.mu.Unlock()
		return errors.New("ACP connection is closing")
	}
	if s.sessionDirs == nil {
		s.sessionDirs = map[acp.SessionId]string{}
	}
	s.sessionDirs[id] = w.agent.SessionsDir()
	_, exists := s.sessions[id]
	if !exists {
		s.sessions[id] = &sessionEntry{id: id, agent: w.agent, workspace: w, tasks: startTaskPump(w.agent, id)}
	}
	s.mu.Unlock()

	if exists {
		s.releaseWorkspace(w)
	}
	return nil
}

func (s *Server) replaceLoadedSession(id acp.SessionId, w *workspaceEntry) error {
	s.mu.Lock()
	if s.closing {
		s.mu.Unlock()
		return errors.New("ACP connection is closing")
	}
	old := s.sessions[id]
	if old != nil && (old.closing || old.cancel != nil) {
		s.mu.Unlock()
		return fmt.Errorf("session %s has a prompt in progress or is closing", id)
	}
	if s.sessionDirs == nil {
		s.sessionDirs = map[acp.SessionId]string{}
	}
	s.sessionDirs[id] = w.agent.SessionsDir()
	sess := &sessionEntry{id: id, agent: w.agent, workspace: w, tasks: startTaskPump(w.agent, id)}
	s.sessions[id] = sess
	s.mu.Unlock()

	if old != nil {
		// Results the replaced entry was still holding move to its successor.
		sess.tasks.restore(old.tasks.stop())
		s.releaseWorkspace(old.workspace)
	}
	return nil
}

func (s *Server) normalizeCwd(cwd string) (string, error) {
	// A virtual filesystem can be rooted at / without a drive on Windows.
	if !vfs.IsHost(s.config.FileSystem()) && vfs.IsAbs(cwd) && !strings.ContainsRune(cwd, 0) {
		return filepath.Clean(cwd), nil
	}
	cwd, _, err := acp.NormalizeSessionRoots(cwd, nil)
	return cwd, err
}

func (s *Server) CloseSession(_ context.Context, params acp.CloseSessionRequest) (acp.CloseSessionResponse, error) {
	s.mu.Lock()
	sess := s.sessions[params.SessionId]
	if sess == nil || sess.closing {
		s.mu.Unlock()
		return acp.CloseSessionResponse{}, nil
	}
	cancel := sess.cancel
	if cancel != nil {
		sess.closing = true
	} else {
		delete(s.sessions, params.SessionId)
	}
	s.mu.Unlock()

	if cancel != nil {
		cancel()
	}
	sess.tasks.close()
	s.releaseWorkspace(sess.workspace)
	return acp.CloseSessionResponse{}, nil
}

func (s *Server) DeleteSession(ctx context.Context, params acp.DeleteSessionRequest) (acp.DeleteSessionResponse, error) {
	s.mu.Lock()
	sess := s.sessions[params.SessionId]
	dir := s.sessionDirs[params.SessionId]
	removeWorkspaceRef := false
	var cancel context.CancelFunc
	if sess != nil && !sess.closing {
		sess.closing = true
		removeWorkspaceRef = true
		cancel = sess.cancel
		if cancel == nil {
			delete(s.sessions, params.SessionId)
		}
	}
	s.mu.Unlock()

	var err error
	if sess != nil {
		// Removing the code-agent session first prevents an active prompt's
		// deferred Save from recreating the session after deletion.
		err = sess.agent.DeleteSession(ctx, string(params.SessionId))
	} else if dir != "" {
		err = session.NewStore(s.config.FileSystem(), dir).Delete(string(params.SessionId))
	}
	if cancel != nil {
		cancel()
	}
	if removeWorkspaceRef {
		// The session is gone; so is anything it had not delivered.
		sess.tasks.stop()
		s.releaseWorkspace(sess.workspace)
	}
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return acp.DeleteSessionResponse{}, err
	}

	s.mu.Lock()
	delete(s.sessionDirs, params.SessionId)
	s.mu.Unlock()
	return acp.DeleteSessionResponse{}, nil
}

func (s *Server) lookupSession(id acp.SessionId) *sessionEntry {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.sessions[id]
}

func (s *Server) retainSession(ctx context.Context, id acp.SessionId, cancel context.CancelFunc) (*sessionEntry, func(), error) {
	for {
		s.mu.Lock()
		if err := ctx.Err(); err != nil {
			s.mu.Unlock()
			return nil, nil, err
		}
		if s.closing {
			s.mu.Unlock()
			return nil, nil, errors.New("ACP connection is closing")
		}
		sess := s.sessions[id]
		if sess == nil {
			s.mu.Unlock()
			return nil, nil, acp.SessionNotFound(id)
		}
		if sess.closing {
			s.mu.Unlock()
			return nil, nil, fmt.Errorf("session %s is closing", id)
		}
		if sess.cancel != nil {
			done := sess.promptDone
			s.mu.Unlock()
			if done == nil {
				return nil, nil, fmt.Errorf("session %s already has a prompt in progress", id)
			}
			select {
			case <-done:
				continue
			case <-ctx.Done():
				return nil, nil, ctx.Err()
			}
		}

		done := make(chan struct{})
		s.workspaceRefs.Add(1)
		sess.workspace.refs++
		sess.cancel = cancel
		sess.promptDone = done
		s.mu.Unlock()
		return sess, func() {
			closeDone := false
			s.mu.Lock()
			if sess.promptDone == done {
				sess.cancel = nil
				sess.promptDone = nil
				closeDone = true
				if s.sessions[id] == sess && sess.closing {
					delete(s.sessions, id)
				}
			}
			s.mu.Unlock()
			if closeDone {
				close(done)
			}
		}, nil
	}
}

func (s *Server) pushWorkspaceUpdates(ctx context.Context, sid acp.SessionId, w *workspaceEntry) {
	ag := w.agent
	if s.conn == nil || ag == nil {
		return
	}
	for _, name := range w.missingMCP {
		_ = acp.Notify(ctx, s.conn, sid, acp.MCPUnavailable(name))
	}
	// ACP exposes skills through its available commands list.
	skills := ag.Workspace().Skills()
	if len(skills) == 0 {
		return
	}
	available := make([]acp.AvailableCommand, 0, len(skills))
	for _, sk := range skills {
		ac := acp.AvailableCommand{
			Name:        sk.Qualified(),
			Description: sk.Description,
		}
		if hint := sk.InvocationHint(); hint != "" {
			ac.Input = &acp.AvailableCommandInput{
				Text: &acp.TextCommandInput{Hint: hint},
			}
		}
		available = append(available, ac)
	}
	sendCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 2*time.Second)
	defer cancel()
	_ = acp.Notify(sendCtx, s.conn, sid, acp.UpdateAvailableCommands(available))
}

// pushSessionInfo reports the title the agent derived for this session, so the
// client can replace its placeholder thread name.
func (s *Server) pushSessionInfo(ctx context.Context, sess *sessionEntry) {
	if s.conn == nil || sess.workspace == nil || sess.workspace.ws == nil {
		return
	}
	info, err := session.NewStore(sess.workspace.ws.System(), sess.agent.SessionsDir()).Load(string(sess.id))
	if err != nil || info.Title == "" {
		return
	}
	if sess.lastTitle == info.Title {
		return
	}
	sess.lastTitle = info.Title

	title := info.Title
	update := acp.SessionInfoUpdate{Title: acp.PatchSet(title)}
	if !info.UpdatedAt.IsZero() {
		u := info.UpdatedAt.UTC().Format(time.RFC3339)
		update.UpdatedAt = acp.PatchSet(u)
	}
	sendCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 2*time.Second)
	defer cancel()
	_ = s.conn.SessionUpdate(sendCtx, acp.SessionNotification{
		SessionId: sess.id,
		Update:    acp.SessionUpdate{SessionInfoUpdate: &update},
	})
}

func (s *Server) Prompt(ctx context.Context, params acp.PromptRequest) (result acp.TurnResult, err error) {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()

	sess, unregister, err := s.retainSession(ctx, params.SessionId, cancel)
	if err != nil {
		return acp.TurnResult{}, err
	}
	defer s.releaseWorkspace(sess.workspace)
	defer unregister()
	defer func() {
		// Cancellation can reach setup, a notification write, or inference.
		// All three are the same terminal outcome for an accepted prompt.
		if errors.Is(err, context.Canceled) {
			result = turnResult(sess, acp.StopReasonCancelled)
			err = nil
		}
	}()

	defer func() {
		if err := sess.agent.Save(string(sess.id)); err != nil {
			slog.Warn("save session failed", "session", sess.id, "err", err)
			return
		}
		s.pushSessionInfo(ctx, sess)
	}()

	defer sess.resetCalls()
	var notifyErr error
	notify := func(u acp.SessionUpdate) {
		if notifyErr != nil {
			return
		}
		sess.track(u)
		sendCtx := ctx
		// Finish tool calls already announced in_progress; a cancelled ctx is not written.
		if ctx.Err() != nil {
			detached, cancel := context.WithTimeout(context.WithoutCancel(ctx), 2*time.Second)
			defer cancel()
			sendCtx = detached
		}
		notifyErr = acp.Notify(sendCtx, s.conn, params.SessionId, u)
		if notifyErr != nil {
			cancel()
		}
	}

	// ACP cannot retract visible updates, so leave Reset unsupported.
	// notifyContent ignores partial calls. Skip those previews at the source
	// so they don't prevent a safe retry while arguments are still arriving.
	ctx = harness.WithoutToolCallPreviews(ctx)
	input := acp.ContentFromBlocks(params.Prompt)
	// Background results that arrived while no turn was running could not
	// start one. They reach the model with this prompt instead.
	held := sess.tasks.take()
	if len(input) > 0 && len(held) > 0 {
		input = append(input, taskContent(held))
	}
	stream, err := sess.agent.Send(ctx, string(sess.id), input)
	if err != nil {
		sess.tasks.restore(held)
		return acp.TurnResult{}, err
	}
	// The turn accepts steering from here on; pick up what arrived meanwhile.
	sess.tasks.flush()
	acp.PromptAccepted(ctx, "")
	for msg, err := range stream {
		if notifyErr != nil {
			return acp.TurnResult{}, notifyErr
		}
		if err != nil {
			return acp.TurnResult{}, err
		}
		for _, c := range msg.Content {
			notifyContent(notify, harness.RoleAssistant, c)
		}
	}
	if notifyErr != nil {
		return acp.TurnResult{}, notifyErr
	}
	return turnResult(sess, acp.StopReasonEndTurn), nil
}

func turnResult(sess *sessionEntry, reason acp.StopReason) acp.TurnResult {
	u := sess.agent.Usage(string(sess.id))
	input := tokenCount(u.InputTokens)
	cacheRead := min(tokenCount(u.CacheReadInputTokens), input)
	cacheWrite := min(tokenCount(u.CacheCreationInputTokens), input-cacheRead)
	output := tokenCount(u.OutputTokens)
	reasoning := min(tokenCount(u.ReasoningTokens), output)
	usage := &acp.Usage{
		InputTokens:  int64(input - cacheRead - cacheWrite),
		OutputTokens: int64(output - reasoning),
		TotalTokens:  int64(addTokenCounts(input, output)),
	}
	if cacheRead > 0 {
		usage.CachedReadTokens = new(int64(cacheRead))
	}
	if cacheWrite > 0 {
		usage.CachedWriteTokens = new(int64(cacheWrite))
	}
	if reasoning > 0 {
		usage.ThoughtTokens = new(int64(reasoning))
	}
	return acp.TurnResult{StopReason: reason, Usage: usage}
}

func tokenCount(n int64) int {
	if n <= 0 {
		return 0
	}
	maxInt := int64(^uint(0) >> 1)
	if n > maxInt {
		return int(maxInt)
	}
	return int(n)
}

func addTokenCounts(a, b int) int {
	maxInt := int(^uint(0) >> 1)
	if b > maxInt-a {
		return maxInt
	}
	return a + b
}

func (s *Server) ListSessions(_ context.Context, params acp.ListSessionsRequest) (acp.ListSessionsResponse, error) {
	if params.Cursor != nil {
		return acp.ListSessionsResponse{}, acp.NewInvalidParams("unknown session list cursor")
	}
	if params.Cwd == nil {
		return acp.ListSessionsResponse{Sessions: []acp.SessionInfo{}}, nil
	}
	cwd, err := s.normalizeCwd(*params.Cwd)
	if err != nil {
		return acp.ListSessionsResponse{}, err
	}

	fsys := s.config.FileSystem()
	dir := code.SessionsDirIn(fsys, cwd)
	infos, err := session.NewStore(fsys, dir).List()
	if err != nil {
		return acp.ListSessionsResponse{}, err
	}
	out := make([]acp.SessionInfo, 0, len(infos))
	for _, si := range infos {
		info := acp.SessionInfo{
			SessionId: acp.SessionId(si.ID),
			Cwd:       cwd,
		}
		if si.Title != "" {
			t := si.Title
			info.Title = &t
		}
		if !si.UpdatedAt.IsZero() {
			u := si.UpdatedAt.UTC().Format(time.RFC3339)
			info.UpdatedAt = &u
		}
		out = append(out, info)
	}
	s.mu.Lock()
	if s.sessionDirs == nil {
		s.sessionDirs = map[acp.SessionId]string{}
	}
	for _, info := range out {
		s.sessionDirs[info.SessionId] = dir
	}
	s.mu.Unlock()
	return acp.ListSessionsResponse{Sessions: out}, nil
}

// ResumeSession attaches a stored session to this connection. A request that
// asks for a replay gets the session's history as updates before the response.
func (s *Server) ResumeSession(ctx context.Context, params acp.ResumeSessionRequest) (acp.ResumeSessionResponse, error) {
	w, messages, err := s.loadAndAttach(ctx, params.Cwd, params.SessionId, params.McpServers)
	if err != nil {
		return acp.ResumeSessionResponse{}, err
	}
	if params.ReplayFrom != nil {
		if err := s.replayMessages(ctx, params.SessionId, messages); err != nil {
			return acp.ResumeSessionResponse{}, err
		}
	}
	s.pushWorkspaceUpdates(ctx, params.SessionId, w)
	return acp.ResumeSessionResponse{
		ConfigOptions: sessionConfigOptions(w.agent, string(params.SessionId)),
	}, nil
}

func (s *Server) ForkSession(ctx context.Context, params acp.ForkSessionRequest) (acp.ForkSessionResponse, error) {
	cwd, err := s.normalizeCwd(params.Cwd)
	if err != nil {
		return acp.ForkSessionResponse{}, err
	}
	servers := params.McpServers
	if err := acp.ValidateMCPServers(servers, serverMCPCapabilities); err != nil {
		return acp.ForkSessionResponse{}, err
	}
	w, err := s.acquireWorkspace(ctx, cwd, servers)
	if err != nil {
		return acp.ForkSessionResponse{}, err
	}
	sid, err := w.agent.ForkSession(ctx, string(params.SessionId), "")
	if err != nil {
		s.releaseWorkspace(w)
		if errors.Is(err, fs.ErrNotExist) {
			return acp.ForkSessionResponse{}, acp.SessionNotFound(params.SessionId)
		}
		return acp.ForkSessionResponse{}, err
	}
	acpSid := acp.SessionId(sid)
	if err := s.registerSession(acpSid, w); err != nil {
		s.releaseWorkspace(w)
		return acp.ForkSessionResponse{}, err
	}
	s.pushWorkspaceUpdates(ctx, acpSid, w)
	return acp.ForkSessionResponse{
		SessionId:     acpSid,
		ConfigOptions: sessionConfigOptions(w.agent, sid),
	}, nil
}

func (s *Server) loadAndAttach(ctx context.Context, cwdParam string, id acp.SessionId, servers []acp.McpServer) (*workspaceEntry, []harness.Message, error) {
	cwd, err := s.normalizeCwd(cwdParam)
	if err != nil {
		return nil, nil, err
	}
	w, err := s.acquireWorkspace(ctx, cwd, servers)
	if err != nil {
		return nil, nil, err
	}
	if err := w.agent.LoadSession(ctx, string(id)); err != nil {
		s.releaseWorkspace(w)
		if errors.Is(err, fs.ErrNotExist) {
			return nil, nil, acp.SessionNotFound(id)
		}
		return nil, nil, fmt.Errorf("session %s not found: %w", id, err)
	}
	if err := s.replaceLoadedSession(id, w); err != nil {
		s.releaseWorkspace(w)
		return nil, nil, err
	}
	return w, w.agent.Messages(string(id)), nil
}

func (s *Server) replayMessages(ctx context.Context, sid acp.SessionId, messages []harness.Message) error {
	var notifyErr error
	for _, m := range messages {
		notify := func(u acp.SessionUpdate) {
			if u.UserMessageChunk != nil && m.InputID != "" {
				u.UserMessageChunk.MessageId = acp.MessageId(m.InputID)
			}
			if notifyErr == nil {
				notifyErr = acp.Notify(ctx, s.conn, sid, u)
			}
		}
		if m.Hidden {
			continue
		}
		for _, c := range m.Content {
			// Injected context sent along with a prompt is not user input.
			if c.Hidden {
				continue
			}
			notifyContent(notify, m.Role, c)
			if notifyErr != nil {
				return notifyErr
			}
		}
	}
	return ctx.Err()
}

func notifyContent(notify func(acp.SessionUpdate), role harness.MessageRole, c harness.Content) {
	switch {
	case c.ToolCall != nil:
		if c.ToolCall.Partial {
			return
		}
		presentation := c.ToolCall.Presentation
		if presentation == nil {
			presentation = harness.NewToolPresentation(
				c.ToolCall.Name, c.ToolCall.Kind, c.ToolCall.Args, c.ToolCall.Locations,
			)
		}
		title := presentation.Title
		if title == "" {
			title = c.ToolCall.Name
		}
		if title == "" {
			title = "Tool call"
		}
		kind := acp.ToolKind(presentation.Kind)
		if kind == "" {
			kind = acp.ToolKindOther
		}
		opts := []acp.ToolCallStartOpt{
			acp.WithStartName(c.ToolCall.Name),
			acp.WithStartKind(kind),
			acp.WithStartStatus(acp.ToolCallStatusInProgress),
		}
		// Locations are rendered as file chips, so the display input does not
		// repeat them.
		if locations := toolLocations(presentation.Locations); len(locations) > 0 {
			opts = append(opts, acp.WithStartLocations(locations))
		}
		if rawInput := parseRawInput(presentation.Args); rawInput != nil {
			opts = append(opts, acp.WithStartRawInput(rawInput))
		}
		// The display input leaves out what the hint says, such as a command.
		if presentation.Hint != "" {
			opts = append(opts, func(call *acp.ToolCall) {
				call.Meta = acp.Meta{acp.MetaKey("hint"): presentation.Hint}
			})
		}
		notify(acp.StartToolCall(
			acp.ToolCallId(c.ToolCall.ID),
			title,
			opts...,
		))
		return
	case c.ToolResult != nil:
		var content []acp.ToolCallContent
		for _, block := range c.ToolResult.Content {
			if block.Text != nil {
				content = append(content, acp.ToolContent(acp.TextBlock(*block.Text)))
			}
			if block.Image != nil && block.Image.Valid() {
				content = append(content, acp.ToolContent(acp.ImageBlock(base64.StdEncoding.EncodeToString(block.Image.Data), block.Image.MIMEType)))
			}
		}
		status := acp.ToolCallStatusCompleted
		if c.ToolResult.IsError {
			status = acp.ToolCallStatusFailed
		}
		opts := []acp.ToolCallUpdateOpt{acp.WithUpdateStatus(status)}
		// A result without content keeps what the call has shown so far.
		if content != nil {
			opts = append(opts, acp.WithUpdateContent(content))
		}
		notify(acp.UpdateToolCall(acp.ToolCallId(c.ToolResult.ID), opts...))
		return
	}

	if c.Reasoning != nil && c.Reasoning.Summary != "" {
		notify(acp.UpdateAgentThoughtText(c.Reasoning.Summary))
	}
	for _, block := range acp.ContentToBlocks([]harness.Content{c}) {
		if role == harness.RoleUser {
			notify(acp.UpdateUserMessage(block))
		} else {
			notify(acp.UpdateAgentMessage(block))
		}
	}
}

func (s *Server) SetSessionConfigOption(ctx context.Context, params acp.SetSessionConfigOptionRequest) (acp.SetSessionConfigOptionResponse, error) {
	if params.ValueId == nil {
		return acp.SetSessionConfigOptionResponse{}, acp.NewInvalidParams("expected select value")
	}
	p := params.ValueId
	sess := s.lookupSession(p.SessionId)
	if sess == nil {
		return acp.SetSessionConfigOptionResponse{}, acp.SessionNotFound(p.SessionId)
	}
	for _, option := range sessionConfigOptions(sess.agent, string(p.SessionId)) {
		selectOption := option.Select
		if selectOption != nil && selectOption.ConfigId == p.ConfigId && selectOption.Options.Ungrouped != nil && !slices.ContainsFunc(*selectOption.Options.Ungrouped, func(o acp.SessionConfigSelectOption) bool { return o.Value == p.Value }) {
			return acp.SetSessionConfigOptionResponse{}, acp.NewInvalidParams("unknown config value")
		}
	}
	switch p.ConfigId {
	case acp.ModeConfigID:
		if err := sess.agent.SetMode(ctx, string(p.SessionId), string(p.Value)); err != nil {
			return acp.SetSessionConfigOptionResponse{}, acp.NewInvalidParams(err.Error())
		}
	case "model":
		if err := sess.agent.SetModel(ctx, string(p.SessionId), string(p.Value)); err != nil {
			return acp.SetSessionConfigOptionResponse{}, err
		}
	case "effort":
		if err := sess.agent.SetEffort(ctx, string(p.SessionId), string(p.Value)); err != nil {
			return acp.SetSessionConfigOptionResponse{}, err
		}
	case "unattended":
		if p.Value != "on" && p.Value != "off" {
			return acp.SetSessionConfigOptionResponse{}, fmt.Errorf("unattended must be on or off")
		}
		if err := sess.agent.SetUnattended(ctx, string(p.SessionId), p.Value == "on"); err != nil {
			return acp.SetSessionConfigOptionResponse{}, err
		}
	default:
		return acp.SetSessionConfigOptionResponse{}, acp.NewInvalidParams(fmt.Sprintf("unknown config id: %s", p.ConfigId))
	}

	return acp.SetSessionConfigOptionResponse{
		ConfigOptions: sessionConfigOptions(sess.agent, string(p.SessionId)),
	}, nil
}

func parseRawInput(args string) any {
	if args == "" {
		return nil
	}
	if json.Valid([]byte(args)) {
		return json.RawMessage(args)
	}
	return args
}

// sessionConfigOptions lists everything a client can set on a session. The
// mode select is last.
func sessionConfigOptions(a *agent.Agent, sid string) []acp.SessionConfigOption {
	options := []acp.SessionConfigOption{
		modelConfigOption(a, sid),
		effortConfigOption(a, sid),
		unattendedConfigOption(a, sid),
	}
	if modes, current := a.Modes(sid); len(modes) > 0 {
		infos := make([]acp.ModeInfo, 0, len(modes))
		for _, m := range modes {
			infos = append(infos, acp.ModeInfo{ID: m.ID, Name: m.Name, Description: m.Description})
		}
		options = append(options, acp.ModeConfigOption(infos, current, code.AgentModeID))
	}
	return options
}

func modelConfigOption(a *agent.Agent, sid string) acp.SessionConfigOption {
	available, current := a.Models(sid)
	opts := make(acp.SessionConfigSelectOptionsUngrouped, 0, len(available))
	foundCurrent := false
	for _, m := range available {
		foundCurrent = foundCurrent || m.ID == current
		opts = append(opts, acp.SessionConfigSelectOption{
			Value: acp.SessionConfigValueId(m.ID),
			Name:  m.Name,
		})
	}
	// Custom gateways can return a model that is not in Wingman's built-in
	// catalog. ACP requires a select's current value to be one of its options.
	if current != "" && !foundCurrent {
		opts = append(opts, acp.SessionConfigSelectOption{
			Value: acp.SessionConfigValueId(current),
			Name:  current,
		})
	}
	return acp.SelectConfigOption("model", "Model", current, opts)
}

func effortConfigOption(a *agent.Agent, sid string) acp.SessionConfigOption {
	current, values := a.Effort(sid)
	opts := make(acp.SessionConfigSelectOptionsUngrouped, 0, len(values))
	for _, v := range values {
		opts = append(opts, acp.SessionConfigSelectOption{
			Value: acp.SessionConfigValueId(v),
			Name:  acp.TitleCase(v),
		})
	}
	return acp.SelectConfigOption("effort", "Effort", current, opts)
}

func unattendedConfigOption(a *agent.Agent, sid string) acp.SessionConfigOption {
	current := "off"
	if a.Unattended(sid) {
		current = "on"
	}
	opts := acp.SessionConfigSelectOptionsUngrouped{
		{Value: "off", Name: "Off"},
		{Value: "on", Name: "On"},
	}
	return acp.SelectConfigOption("unattended", "Unattended", current, opts)
}

func toolLocations(locations []harness.ToolLocation) []acp.ToolCallLocation {
	result := make([]acp.ToolCallLocation, 0, len(locations))
	for _, location := range locations {
		if location.Path == "" {
			continue
		}
		mapped := acp.ToolCallLocation{Path: location.Path}
		if location.Line > 0 {
			mapped.Line = new(int64(location.Line))
		}
		result = append(result, mapped)
	}
	return result
}

func (s *Server) SetClientConnection(conn acp.ClientConnection) { s.conn = conn }
