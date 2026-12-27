package acp

import (
	"context"
	"encoding/json"
	"path/filepath"
	"slices"
	"strings"
)

// Setup arrays are optional, but null does not mean an empty list. Ignore
// additionalDirectories entirely if the agent does not advertise it.
func decodeSetup[T any](c *AgentConnection, raw json.RawMessage, target *T, lists ...string) error {
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(raw, &fields); err != nil || fields == nil {
		return NewInvalidParams("expected an object")
	}
	if c.capabilities.AdditionalDirectories == nil {
		if _, ok := fields["additionalDirectories"]; ok {
			delete(fields, "additionalDirectories")
			raw, _ = json.Marshal(fields)
		}
	} else {
		lists = append(lists, "additionalDirectories")
	}
	for _, name := range lists {
		if value, ok := fields[name]; ok && !present(value) {
			return NewInvalidParams(name + " must be an array")
		}
	}
	if err := decodeParams(raw, target); err != nil {
		return NewInvalidParams(err.Error())
	}
	return nil
}

func (c *AgentConnection) sessionOptions(ctx context.Context, raw json.RawMessage) (any, error) {
	provider, ok := c.agent.(SessionOptionsProvider)
	if !ok || c.capabilities.Options == nil {
		return nil, NewMethodNotFound(MethodSessionOptions)
	}
	var p SessionOptionsRequest
	if err := decodeSetup(c, raw, &p); err != nil {
		return nil, err
	}
	cwd, dirs, err := NormalizeSessionRoots(p.Cwd, p.AdditionalDirectories)
	if err != nil {
		return nil, err
	}
	p.Cwd, p.AdditionalDirectories = cwd, dirs
	return provider.SessionOptions(ctx, p)
}

type initialConfigKey struct{}

// A plain resume can change options while the current prompt keeps running.
// Reuse the same setter, suppressing intermediate config notifications.
func (c *AgentConnection) configureActive(ctx context.Context, id SessionId, s *agentSession, initial []InitialSessionConfigOption) error {
	if err := s.settings.Lock(ctx); err != nil {
		return err
	}
	defer s.settings.Unlock()
	c.mu.Lock()
	if s.closed {
		c.mu.Unlock()
		return context.Canceled
	}
	options := s.config
	ctx, cancel := context.WithCancel(ctx)
	stop := context.AfterFunc(s.ctx, cancel)
	c.mu.Unlock()
	defer func() { stop(); cancel() }()
	ctx = context.WithValue(ctx, initialConfigKey{}, true)
	options, err := ApplyInitialConfig(id, initial, options, func(request SetSessionConfigOptionRequest) (SetSessionConfigOptionResponse, error) {
		return c.agent.SetSessionConfigOption(ctx, request)
	})
	c.mu.Lock()
	defer c.mu.Unlock()
	s.config = options
	if err != nil {
		_ = c.sendLocked(c.ctx, id, SessionUpdate{ConfigOptionUpdate: &ConfigOptionUpdate{ConfigOptions: options}})
		return err
	}
	s.lastConfig, _ = json.Marshal(nonNil(options))
	return nil
}

// NormalizeSessionTitle returns the plain text stored and reported to clients.
func NormalizeSessionTitle(title string) (string, error) {
	title = strings.Join(strings.Fields(title), " ")
	if title == "" || strings.ContainsRune(title, '\x00') {
		return "", NewRequestError(CodeInvalidParams, "Session title must contain text and no NUL characters", nil)
	}
	return title, nil
}

func (c *AgentConnection) setTitle(ctx context.Context, raw json.RawMessage) (any, error) {
	setter, ok := c.agent.(SessionTitleSetter)
	if !ok || c.capabilities.Title == nil {
		return nil, NewMethodNotFound(MethodSessionSetTitle)
	}
	p, err := decodeRequest[SetSessionTitleRequest](raw)
	if err != nil {
		return nil, err
	}
	if p.SessionId == "" {
		return nil, NewInvalidParams("sessionId is required")
	}
	p.Title, err = NormalizeSessionTitle(p.Title)
	if err != nil {
		return nil, err
	}
	response, err := setter.SetSessionTitle(ctx, p)
	if err != nil {
		return nil, err
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if s := c.sessions[p.SessionId]; s != nil && s.ready && !s.closed {
		update := SessionUpdate{SessionInfoUpdate: &SessionInfoUpdate{Title: PatchSet(response.Title)}}
		if s.replaying {
			s.afterReplay = append(s.afterReplay, update)
			return response, nil
		}
		if err := c.updateLocked(ctx, p.SessionId, s, update); err != nil {
			return nil, err
		}
	}
	return response, nil
}

// The CLIs defer indexing a new session until its first turn. A user can
// already name that draft, and a subsequent session/list must show the name.
func (c *AgentConnection) listSessions(ctx context.Context, p ListSessionsRequest) (ListSessionsResponse, error) {
	result, err := c.agent.ListSessions(ctx, p)
	if err != nil || p.Cursor != nil || c.capabilities.Title == nil {
		return result, err
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	var drafts []SessionInfo
	for id, s := range c.sessions {
		if !s.draft || !s.ready || s.closed || s.info.Title.Ptr() == nil ||
			p.Cwd != nil && filepath.Clean(*p.Cwd) != s.cwd {
			continue
		}
		if i := slices.IndexFunc(result.Sessions, func(info SessionInfo) bool { return info.SessionId == id }); i >= 0 {
			result.Sessions[i].Title = s.info.Title.Ptr()
			continue
		}
		drafts = append(drafts, SessionInfo{SessionId: id, Cwd: s.cwd, Title: s.info.Title.Ptr()})
	}
	if len(drafts) > 0 {
		slices.SortFunc(drafts, func(a, b SessionInfo) int { return strings.Compare(string(a.SessionId), string(b.SessionId)) })
		result.Sessions = append(drafts, result.Sessions...)
	}
	return result, nil
}
