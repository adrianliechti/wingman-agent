package acp

import (
	"encoding/json"
	"fmt"
)

// Method names of ACP v2.
const (
	MethodInitialize               = "initialize"
	MethodAuthLogin                = "auth/login"
	MethodAuthLogout               = "auth/logout"
	MethodAuthStatus               = "auth/status"
	MethodAuthStatusUpdate         = "auth/status_update"
	MethodSessionNew               = "session/new"
	MethodSessionOptions           = "session/options"
	MethodSessionResume            = "session/resume"
	MethodSessionFork              = "session/fork"
	MethodSessionClose             = "session/close"
	MethodSessionList              = "session/list"
	MethodSessionDelete            = "session/delete"
	MethodSessionSetTitle          = "session/set_title"
	MethodSessionSetConfigOption   = "session/set_config_option"
	MethodSessionPrompt            = "session/prompt"
	MethodSessionCancel            = "session/cancel"
	MethodSessionUpdate            = "session/update"
	MethodSessionRequestPermission = "session/request_permission"
	MethodElicitationCreate        = "elicitation/create"
	MethodElicitationComplete      = "elicitation/complete"
)

type Implementation struct {
	Name    string  `json:"name"`
	Title   *string `json:"title,omitempty"`
	Version string  `json:"version"`
	Meta    Meta    `json:"_meta,omitempty"`
}

// Capability is a capability without settings: present means supported.
type Capability struct {
	Meta Meta `json:"_meta,omitempty"`
}

type InitializeRequest struct {
	ProtocolVersion ProtocolVersion     `json:"protocolVersion"`
	Info            Implementation      `json:"info"`
	Capabilities    *ClientCapabilities `json:"capabilities,omitempty"`
	Meta            Meta                `json:"_meta,omitempty"`
}

type InitializeResponse struct {
	ProtocolVersion ProtocolVersion    `json:"protocolVersion"`
	Info            Implementation     `json:"info"`
	Capabilities    *AgentCapabilities `json:"capabilities,omitempty"`
	AuthMethods     []AuthMethod       `json:"authMethods"`
	Meta            Meta               `json:"_meta,omitempty"`
}

func (r InitializeResponse) MarshalJSON() ([]byte, error) {
	type plain InitializeResponse
	p := plain(r)
	p.AuthMethods = nonNil(p.AuthMethods)
	return json.Marshal(p)
}

type ClientCapabilities struct {
	Auth        *ClientAuthCapabilities  `json:"auth,omitempty"`
	Elicitation *ElicitationCapabilities `json:"elicitation,omitempty"`
	Meta        Meta                     `json:"_meta,omitempty"`
}

type ClientAuthCapabilities struct {
	Terminal *Capability `json:"terminal,omitempty"`
	Meta     Meta        `json:"_meta,omitempty"`
}

type ElicitationCapabilities struct {
	Form *Capability `json:"form,omitempty"`
	Url  *Capability `json:"url,omitempty"`
	Meta Meta        `json:"_meta,omitempty"`
}

type AgentCapabilities struct {
	Session *SessionCapabilities   `json:"session,omitempty"`
	Auth    *AgentAuthCapabilities `json:"auth,omitempty"`
	Meta    Meta                   `json:"_meta,omitempty"`
}

type AgentAuthCapabilities struct {
	Status *Capability `json:"status,omitempty"`
	Meta   Meta        `json:"_meta,omitempty"`
}

// SessionCapabilities says what an agent supports beyond the baseline
// session methods. Fork is not part of the stable protocol yet.
type SessionCapabilities struct {
	Prompt                *PromptCapabilities              `json:"prompt,omitempty"`
	Mcp                   *McpCapabilities                 `json:"mcp,omitempty"`
	Delete                *Capability                      `json:"delete,omitempty"`
	AdditionalDirectories *Capability                      `json:"additionalDirectories,omitempty"`
	SystemPrompt          *SessionSystemPromptCapabilities `json:"systemPrompt,omitempty"`
	Fork                  *Capability                      `json:"fork,omitempty"`
	Title                 *Capability                      `json:"title,omitempty"`
	Options               *Capability                      `json:"options,omitempty"`
	Meta                  Meta                             `json:"_meta,omitempty"`
}

type PromptCapabilities struct {
	Image           *Capability `json:"image,omitempty"`
	Audio           *Capability `json:"audio,omitempty"`
	EmbeddedContext *Capability `json:"embeddedContext,omitempty"`
	Meta            Meta        `json:"_meta,omitempty"`
}

type McpCapabilities struct {
	Stdio *Capability `json:"stdio,omitempty"`
	Http  *Capability `json:"http,omitempty"`
	Meta  Meta        `json:"_meta,omitempty"`
}

type SessionSystemPromptCapabilities struct {
	Mode *SessionSystemPromptModeCapabilities `json:"mode,omitempty"`
	Meta Meta                                 `json:"_meta,omitempty"`
}

type SessionSystemPromptModeCapabilities struct {
	Override *Capability `json:"override,omitempty"`
	Meta     Meta        `json:"_meta,omitempty"`
}

// AuthMethod is a way to log in that an agent offers.
type AuthMethod struct {
	Agent    *AuthMethodAgent
	Terminal *AuthMethodTerminal
	Other    json.RawMessage
}

type AuthMethodAgent struct {
	MethodId    AuthMethodId `json:"methodId"`
	Name        string       `json:"name"`
	Description *string      `json:"description,omitempty"`
	Meta        Meta         `json:"_meta,omitempty"`
}

type AuthMethodTerminal struct {
	MethodId    AuthMethodId  `json:"methodId"`
	Name        string        `json:"name"`
	Description *string       `json:"description,omitempty"`
	Args        []string      `json:"args,omitempty"`
	Env         []EnvVariable `json:"env,omitempty"`
	Meta        Meta          `json:"_meta,omitempty"`
}

func (m AuthMethod) MarshalJSON() ([]byte, error) {
	switch {
	case m.Agent != nil:
		return tagged("type", "agent", m.Agent)
	case m.Terminal != nil:
		return tagged("type", "terminal", m.Terminal)
	case len(m.Other) > 0:
		return m.Other, nil
	}
	return nil, fmt.Errorf("acp: empty auth method")
}

func (m *AuthMethod) UnmarshalJSON(data []byte) error {
	tag, err := tagOf(data, "type")
	if err != nil {
		return err
	}
	*m = AuthMethod{}
	switch tag {
	case "agent":
		m.Agent = &AuthMethodAgent{}
		return json.Unmarshal(data, m.Agent)
	case "terminal":
		m.Terminal = &AuthMethodTerminal{}
		return json.Unmarshal(data, m.Terminal)
	}
	m.Other = append(json.RawMessage(nil), data...)
	return nil
}

// ID returns the method's ID whatever its type.
func (m AuthMethod) ID() AuthMethodId {
	switch {
	case m.Agent != nil:
		return m.Agent.MethodId
	case m.Terminal != nil:
		return m.Terminal.MethodId
	}
	var other struct {
		MethodId AuthMethodId `json:"methodId"`
	}
	_ = json.Unmarshal(m.Other, &other)
	return other.MethodId
}

type LoginRequest struct {
	MethodId AuthMethodId `json:"methodId"`
	Meta     Meta         `json:"_meta,omitempty"`
}

type LoginResponse struct {
	Meta Meta `json:"_meta,omitempty"`
}

type LogoutRequest struct {
	Meta Meta `json:"_meta,omitempty"`
}

type LogoutResponse struct {
	Meta Meta `json:"_meta,omitempty"`
}

type AuthState string

const (
	AuthStateAuthenticated   AuthState = "authenticated"
	AuthStateUnauthenticated AuthState = "unauthenticated"
	AuthStateNotRequired     AuthState = "not_required"
	AuthStateUnknown         AuthState = "unknown"
)

type AuthAccount struct {
	Label        string  `json:"label"`
	Description  *string `json:"description,omitempty"`
	Active       *bool   `json:"active,omitempty"`
	Name         *string `json:"name,omitempty"`
	Email        *string `json:"email,omitempty"`
	Organization *string `json:"organization,omitempty"`
	Meta         Meta    `json:"_meta,omitempty"`
}

type AuthStatusRequest struct {
	Meta Meta `json:"_meta,omitempty"`
}

type AuthStatusResponse struct {
	State    AuthState     `json:"state"`
	Accounts []AuthAccount `json:"accounts,omitempty"`
	Meta     Meta          `json:"_meta,omitempty"`
}

type EnvVariable struct {
	Name  string `json:"name"`
	Value string `json:"value"`
	Meta  Meta   `json:"_meta,omitempty"`
}

func (v *EnvVariable) UnmarshalJSON(data []byte) error {
	type plain EnvVariable
	return unmarshalRequired(data, (*plain)(v), "name", "value")
}

type HttpHeader struct {
	Name  string `json:"name"`
	Value string `json:"value"`
	Meta  Meta   `json:"_meta,omitempty"`
}

func (h *HttpHeader) UnmarshalJSON(data []byte) error {
	type plain HttpHeader
	return unmarshalRequired(data, (*plain)(h), "name", "value")
}

// McpServer is an MCP server the agent connects to for a session.
type McpServer struct {
	Stdio *McpServerStdio
	Http  *McpServerHttp
	Other json.RawMessage
}

type McpServerStdio struct {
	Name    string        `json:"name"`
	Command string        `json:"command"`
	Args    []string      `json:"args,omitempty"`
	Env     []EnvVariable `json:"env,omitempty"`
	Meta    Meta          `json:"_meta,omitempty"`
}

type McpServerHttp struct {
	Name    string       `json:"name"`
	Url     string       `json:"url"`
	Headers []HttpHeader `json:"headers,omitempty"`
	Meta    Meta         `json:"_meta,omitempty"`
}

func (s McpServer) MarshalJSON() ([]byte, error) {
	switch {
	case s.Stdio != nil:
		return tagged("type", "stdio", s.Stdio)
	case s.Http != nil:
		return tagged("type", "http", s.Http)
	case len(s.Other) > 0:
		return s.Other, nil
	}
	return nil, fmt.Errorf("acp: empty MCP server")
}

func (s *McpServer) UnmarshalJSON(data []byte) error {
	tag, err := tagOf(data, "type")
	if err != nil {
		return err
	}
	*s = McpServer{}
	switch tag {
	case "stdio":
		s.Stdio = &McpServerStdio{}
		if err := checkArrays(data, "args", "env"); err != nil {
			return err
		}
		return unmarshalRequired(data, s.Stdio, "name", "command")
	case "http":
		s.Http = &McpServerHttp{}
		if err := checkArrays(data, "headers"); err != nil {
			return err
		}
		return unmarshalRequired(data, s.Http, "name", "url")
	}
	s.Other = append(json.RawMessage(nil), data...)
	return nil
}

// A missing list is optional. JSON null (including an element like
// args:[null]) would otherwise silently decode as the Go zero value.
func checkArrays(data []byte, keys ...string) error {
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(data, &fields); err != nil {
		return err
	}
	for _, key := range keys {
		value, ok := fields[key]
		if !ok {
			continue
		}
		var items []json.RawMessage
		if !present(value) || json.Unmarshal(value, &items) != nil {
			return fmt.Errorf("acp: %s must be an array", key)
		}
		for _, item := range items {
			if !present(item) {
				return fmt.Errorf("acp: %s must not contain null", key)
			}
		}
	}
	return nil
}

// Type returns the server's transport type, also for one this package does
// not know.
func (s McpServer) Type() string {
	switch {
	case s.Stdio != nil:
		return "stdio"
	case s.Http != nil:
		return "http"
	}
	tag, _ := tagOf(s.Other, "type")
	return tag
}

type SystemPromptMode string

const (
	SystemPromptModeAppend   SystemPromptMode = "append"
	SystemPromptModeOverride SystemPromptMode = "override"
)

type SystemPrompt struct {
	Mode    SystemPromptMode `json:"mode"`
	Content []ContentBlock   `json:"content"`
	Meta    Meta             `json:"_meta,omitempty"`
}

type SessionOptionsRequest struct {
	Cwd                   string     `json:"cwd"`
	AdditionalDirectories []string   `json:"additionalDirectories,omitempty"`
	SessionId             *SessionId `json:"sessionId,omitempty"`
	Meta                  Meta       `json:"_meta,omitempty"`
}

type SessionOptionsResponse struct {
	ConfigOptions     []SessionConfigOption `json:"configOptions,omitempty"`
	AvailableCommands []AvailableCommand    `json:"availableCommands,omitempty"`
	Meta              Meta                  `json:"_meta,omitempty"`
}

type NewSessionRequest struct {
	ConfigOptions         []InitialSessionConfigOption `json:"configOptions,omitempty"`
	Cwd                   string                       `json:"cwd"`
	AdditionalDirectories []string                     `json:"additionalDirectories,omitempty"`
	McpServers            []McpServer                  `json:"mcpServers,omitempty"`
	SystemPrompt          *SystemPrompt                `json:"systemPrompt,omitempty"`
	Meta                  Meta                         `json:"_meta,omitempty"`
}

type NewSessionResponse struct {
	SessionId         SessionId             `json:"sessionId"`
	ConfigOptions     []SessionConfigOption `json:"configOptions,omitempty"`
	AvailableCommands []AvailableCommand    `json:"availableCommands,omitempty"`
	Meta              Meta                  `json:"_meta,omitempty"`
}

// ReplayFrom asks an agent to replay a session's history while resuming it.
type ReplayFrom struct {
	Start *ReplayFromStart
	Other json.RawMessage
}

type ReplayFromStart struct {
	Meta Meta `json:"_meta,omitempty"`
}

func (r ReplayFrom) MarshalJSON() ([]byte, error) {
	switch {
	case r.Start != nil:
		return tagged("type", "start", r.Start)
	case len(r.Other) > 0:
		return r.Other, nil
	}
	return nil, fmt.Errorf("acp: empty replay position")
}

func (r *ReplayFrom) UnmarshalJSON(data []byte) error {
	tag, err := tagOf(data, "type")
	if err != nil {
		return err
	}
	*r = ReplayFrom{}
	if tag == "start" {
		r.Start = &ReplayFromStart{}
		return json.Unmarshal(data, r.Start)
	}
	r.Other = append(json.RawMessage(nil), data...)
	return nil
}

type ResumeSessionRequest struct {
	ConfigOptions         []InitialSessionConfigOption `json:"configOptions,omitempty"`
	SessionId             SessionId                    `json:"sessionId"`
	Cwd                   string                       `json:"cwd"`
	AdditionalDirectories []string                     `json:"additionalDirectories,omitempty"`
	McpServers            []McpServer                  `json:"mcpServers,omitempty"`
	ReplayFrom            *ReplayFrom                  `json:"replayFrom,omitempty"`
	SystemPrompt          *SystemPrompt                `json:"systemPrompt,omitempty"`
	Meta                  Meta                         `json:"_meta,omitempty"`
}

type ResumeSessionResponse struct {
	// ForkPoint is a backend history position. Only the connection's
	// opaque cursor ID crosses the ACP wire.
	ForkPoint         string                `json:"-"`
	ConfigOptions     []SessionConfigOption `json:"configOptions,omitempty"`
	AvailableCommands []AvailableCommand    `json:"availableCommands,omitempty"`
	Meta              Meta                  `json:"_meta,omitempty"`
}

// ForkSessionRequest is not part of the stable protocol yet.
type ForkSessionRequest struct {
	// ForkPoint is a backend history position. Only the connection's
	// opaque cursor ID crosses the ACP wire.
	ForkPoint             string                       `json:"-"`
	ConfigOptions         []InitialSessionConfigOption `json:"configOptions,omitempty"`
	SessionId             SessionId                    `json:"sessionId"`
	CursorId              *string                      `json:"cursorId,omitempty"`
	Cwd                   string                       `json:"cwd"`
	AdditionalDirectories []string                     `json:"additionalDirectories,omitempty"`
	McpServers            []McpServer                  `json:"mcpServers,omitempty"`
	SystemPrompt          *SystemPrompt                `json:"systemPrompt,omitempty"`
	Meta                  Meta                         `json:"_meta,omitempty"`
}

type ForkSessionResponse struct {
	SessionId         SessionId             `json:"sessionId"`
	ConfigOptions     []SessionConfigOption `json:"configOptions,omitempty"`
	AvailableCommands []AvailableCommand    `json:"availableCommands,omitempty"`
	Meta              Meta                  `json:"_meta,omitempty"`
}

type CloseSessionRequest struct {
	SessionId SessionId `json:"sessionId"`
	Meta      Meta      `json:"_meta,omitempty"`
}

type CloseSessionResponse struct {
	Meta Meta `json:"_meta,omitempty"`
}

type DeleteSessionRequest struct {
	SessionId SessionId `json:"sessionId"`
	Meta      Meta      `json:"_meta,omitempty"`
}

type DeleteSessionResponse struct {
	Meta Meta `json:"_meta,omitempty"`
}

type SetSessionTitleRequest struct {
	SessionId SessionId `json:"sessionId"`
	Title     string    `json:"title"`
	Meta      Meta      `json:"_meta,omitempty"`
}

type SetSessionTitleResponse struct {
	Title string `json:"title"`
	Meta  Meta   `json:"_meta,omitempty"`
}

type ListSessionsRequest struct {
	Cwd    *string `json:"cwd,omitempty"`
	Cursor *string `json:"cursor,omitempty"`
	Meta   Meta    `json:"_meta,omitempty"`
}

type SessionInfo struct {
	SessionId             SessionId `json:"sessionId"`
	Cwd                   string    `json:"cwd"`
	AdditionalDirectories []string  `json:"additionalDirectories,omitempty"`
	Title                 *string   `json:"title,omitempty"`
	UpdatedAt             *string   `json:"updatedAt,omitempty"`
	Meta                  Meta      `json:"_meta,omitempty"`
}

type ListSessionsResponse struct {
	Sessions   []SessionInfo `json:"sessions"`
	NextCursor *string       `json:"nextCursor,omitempty"`
	Meta       Meta          `json:"_meta,omitempty"`
}

func (r ListSessionsResponse) MarshalJSON() ([]byte, error) {
	type plain ListSessionsResponse
	p := plain(r)
	p.Sessions = nonNil(p.Sessions)
	return json.Marshal(p)
}

type SessionConfigOptionCategory string

const (
	SessionConfigOptionCategoryMode         SessionConfigOptionCategory = "mode"
	SessionConfigOptionCategoryModel        SessionConfigOptionCategory = "model"
	SessionConfigOptionCategoryModelConfig  SessionConfigOptionCategory = "model_config"
	SessionConfigOptionCategorySpeed        SessionConfigOptionCategory = "speed"
	SessionConfigOptionCategoryThoughtLevel SessionConfigOptionCategory = "thought_level"
)

// SessionConfigOption is a setting of a session that the user can change.
type SessionConfigOption struct {
	Select  *SessionConfigOptionSelect
	Boolean *SessionConfigOptionBoolean
	Other   json.RawMessage
}

type SessionConfigOptionSelect struct {
	ConfigId     SessionConfigId              `json:"configId"`
	Name         string                       `json:"name"`
	Description  *string                      `json:"description,omitempty"`
	Category     *SessionConfigOptionCategory `json:"category,omitempty"`
	CurrentValue SessionConfigValueId         `json:"currentValue"`
	Options      SessionConfigSelectOptions   `json:"options"`
	Meta         Meta                         `json:"_meta,omitempty"`
}

type SessionConfigOptionBoolean struct {
	ConfigId     SessionConfigId              `json:"configId"`
	Name         string                       `json:"name"`
	Description  *string                      `json:"description,omitempty"`
	Category     *SessionConfigOptionCategory `json:"category,omitempty"`
	CurrentValue bool                         `json:"currentValue"`
	Meta         Meta                         `json:"_meta,omitempty"`
}

// SessionConfigSelectOptions is a flat list of values or a list of groups.
type SessionConfigSelectOptions struct {
	Ungrouped *SessionConfigSelectOptionsUngrouped
	Grouped   *SessionConfigSelectOptionsGrouped
}

type (
	SessionConfigSelectOptionsUngrouped []SessionConfigSelectOption
	SessionConfigSelectOptionsGrouped   []SessionConfigSelectGroup
)

type SessionConfigSelectOption struct {
	Value       SessionConfigValueId `json:"value"`
	Name        string               `json:"name"`
	Description *string              `json:"description,omitempty"`
	Meta        Meta                 `json:"_meta,omitempty"`
}

type SessionConfigSelectGroup struct {
	GroupId SessionConfigGroupId        `json:"groupId"`
	Name    string                      `json:"name"`
	Options []SessionConfigSelectOption `json:"options"`
	Meta    Meta                        `json:"_meta,omitempty"`
}

func (o SessionConfigOption) MarshalJSON() ([]byte, error) {
	switch {
	case o.Select != nil:
		return tagged("type", "select", o.Select)
	case o.Boolean != nil:
		return tagged("type", "boolean", o.Boolean)
	case len(o.Other) > 0:
		return o.Other, nil
	}
	return nil, fmt.Errorf("acp: empty config option")
}

func (o *SessionConfigOption) UnmarshalJSON(data []byte) error {
	tag, err := tagOf(data, "type")
	if err != nil {
		return err
	}
	*o = SessionConfigOption{}
	switch tag {
	case "select":
		o.Select = &SessionConfigOptionSelect{}
		return json.Unmarshal(data, o.Select)
	case "boolean":
		o.Boolean = &SessionConfigOptionBoolean{}
		return json.Unmarshal(data, o.Boolean)
	}
	o.Other = append(json.RawMessage(nil), data...)
	return nil
}

// ID returns the option's ID whatever its type.
func (o SessionConfigOption) ID() SessionConfigId {
	switch {
	case o.Select != nil:
		return o.Select.ConfigId
	case o.Boolean != nil:
		return o.Boolean.ConfigId
	}
	var other struct {
		ConfigId SessionConfigId `json:"configId"`
	}
	_ = json.Unmarshal(o.Other, &other)
	return other.ConfigId
}

func (o SessionConfigSelectOptions) MarshalJSON() ([]byte, error) {
	if o.Grouped != nil {
		groups := make([]SessionConfigSelectGroup, len(*o.Grouped))
		for i, group := range *o.Grouped {
			group.Options = nonNil(group.Options)
			groups[i] = group
		}
		return json.Marshal(groups)
	}
	if o.Ungrouped != nil {
		return json.Marshal(nonNil([]SessionConfigSelectOption(*o.Ungrouped)))
	}
	return []byte("[]"), nil
}

func (o *SessionConfigSelectOptions) UnmarshalJSON(data []byte) error {
	var items []map[string]json.RawMessage
	if err := json.Unmarshal(data, &items); err != nil {
		return err
	}
	*o = SessionConfigSelectOptions{}
	if len(items) > 0 {
		if _, grouped := items[0]["groupId"]; grouped {
			o.Grouped = &SessionConfigSelectOptionsGrouped{}
			return json.Unmarshal(data, o.Grouped)
		}
	}
	o.Ungrouped = &SessionConfigSelectOptionsUngrouped{}
	return json.Unmarshal(data, o.Ungrouped)
}

// SetSessionConfigOptionRequest sets a select option to one of its values or
// a boolean option to true or false.
type SetSessionConfigOptionRequest struct {
	ValueId *SetSessionConfigOptionValueId
	Boolean *SetSessionConfigOptionBoolean
	Other   json.RawMessage
}

type SetSessionConfigOptionValueId struct {
	SessionId SessionId            `json:"sessionId"`
	ConfigId  SessionConfigId      `json:"configId"`
	Value     SessionConfigValueId `json:"value"`
	Meta      Meta                 `json:"_meta,omitempty"`
}

type SetSessionConfigOptionBoolean struct {
	SessionId SessionId       `json:"sessionId"`
	ConfigId  SessionConfigId `json:"configId"`
	Value     bool            `json:"value"`
	Meta      Meta            `json:"_meta,omitempty"`
}

func (r SetSessionConfigOptionRequest) MarshalJSON() ([]byte, error) {
	switch {
	case r.ValueId != nil:
		return tagged("type", "id", r.ValueId)
	case r.Boolean != nil:
		return tagged("type", "boolean", r.Boolean)
	case len(r.Other) > 0:
		return r.Other, nil
	}
	return nil, fmt.Errorf("acp: empty config value")
}

func (r *SetSessionConfigOptionRequest) UnmarshalJSON(data []byte) error {
	tag, err := tagOf(data, "type")
	if err != nil {
		return err
	}
	*r = SetSessionConfigOptionRequest{}
	if tag == "id" || tag == "boolean" {
		if err := requireFields(data, "sessionId", "configId", "value"); err != nil {
			return err
		}
	}
	switch tag {
	case "id":
		r.ValueId = &SetSessionConfigOptionValueId{}
		return json.Unmarshal(data, r.ValueId)
	case "boolean":
		r.Boolean = &SetSessionConfigOptionBoolean{}
		return json.Unmarshal(data, r.Boolean)
	}
	r.Other = append(json.RawMessage(nil), data...)
	return nil
}

// Target returns the session and the option the request is about.
func (r SetSessionConfigOptionRequest) Target() (SessionId, SessionConfigId) {
	switch {
	case r.ValueId != nil:
		return r.ValueId.SessionId, r.ValueId.ConfigId
	case r.Boolean != nil:
		return r.Boolean.SessionId, r.Boolean.ConfigId
	}
	var other struct {
		SessionId SessionId       `json:"sessionId"`
		ConfigId  SessionConfigId `json:"configId"`
	}
	_ = json.Unmarshal(r.Other, &other)
	return other.SessionId, other.ConfigId
}

type SetSessionConfigOptionResponse struct {
	ConfigOptions []SessionConfigOption `json:"configOptions"`
	Meta          Meta                  `json:"_meta,omitempty"`
}

func (r SetSessionConfigOptionResponse) MarshalJSON() ([]byte, error) {
	type plain SetSessionConfigOptionResponse
	p := plain(r)
	p.ConfigOptions = nonNil(p.ConfigOptions)
	return json.Marshal(p)
}

// AvailableCommand is a slash command the agent offers in a session.
type AvailableCommand struct {
	Name        string                 `json:"name"`
	Description string                 `json:"description"`
	Input       *AvailableCommandInput `json:"input,omitempty"`
	Meta        Meta                   `json:"_meta,omitempty"`

	// Other is an entry of a kind this package does not know, as it was
	// sent. Such an entry has no other field set and cannot be invoked.
	Other json.RawMessage `json:"-"`
}

func (c AvailableCommand) MarshalJSON() ([]byte, error) {
	if len(c.Other) > 0 {
		return c.Other, nil
	}
	type plain AvailableCommand
	return tagged("type", "command", plain(c))
}

func (c *AvailableCommand) UnmarshalJSON(data []byte) error {
	tag, err := tagOf(data, "type")
	if err != nil {
		return err
	}
	if tag != "" && tag != "command" {
		*c = AvailableCommand{Other: append(json.RawMessage(nil), data...)}
		return nil
	}
	type plain AvailableCommand
	var decoded plain
	if err := json.Unmarshal(data, &decoded); err != nil {
		return err
	}
	*c = AvailableCommand(decoded)
	return nil
}

// AvailableCommandInput describes what follows a command's name.
type AvailableCommandInput struct {
	Text  *TextCommandInput
	Other json.RawMessage
}

type TextCommandInput struct {
	Hint string `json:"hint"`
	Meta Meta   `json:"_meta,omitempty"`
}

func (i AvailableCommandInput) MarshalJSON() ([]byte, error) {
	switch {
	case i.Text != nil:
		return tagged("type", "text", i.Text)
	case len(i.Other) > 0:
		return i.Other, nil
	}
	return nil, fmt.Errorf("acp: empty command input")
}

func (i *AvailableCommandInput) UnmarshalJSON(data []byte) error {
	tag, err := tagOf(data, "type")
	if err != nil {
		return err
	}
	*i = AvailableCommandInput{}
	if tag == "text" {
		i.Text = &TextCommandInput{}
		return json.Unmarshal(data, i.Text)
	}
	i.Other = append(json.RawMessage(nil), data...)
	return nil
}

type PromptRequest struct {
	SessionId      SessionId      `json:"sessionId"`
	Prompt         []ContentBlock `json:"prompt"`
	IdempotencyKey *string        `json:"idempotencyKey,omitempty"`
	Meta           Meta           `json:"_meta,omitempty"`
}

func (r PromptRequest) MarshalJSON() ([]byte, error) {
	type plain PromptRequest
	p := plain(r)
	p.Prompt = nonNil(p.Prompt)
	return json.Marshal(p)
}

// PromptResponse accepts a prompt. MessageId names the user message the
// prompt became; the turn's end arrives later as a state update.
type PromptResponse struct {
	MessageId MessageId `json:"messageId"`
	Meta      Meta      `json:"_meta,omitempty"`
}

type CancelNotification struct {
	SessionId SessionId `json:"sessionId"`
	Meta      Meta      `json:"_meta,omitempty"`
}

type StopReason string

const (
	StopReasonEndTurn         StopReason = "end_turn"
	StopReasonMaxTokens       StopReason = "max_tokens"
	StopReasonMaxTurnRequests StopReason = "max_turn_requests"
	StopReasonRefusal         StopReason = "refusal"
	StopReasonCancelled       StopReason = "cancelled"
	StopReasonError           StopReason = "error"
)

// Usage is the local turn result used by Wingman's adapters and benchmarks.
// Input and output exclude the separately counted cache and reasoning tokens.
// On the ACP wire, TokenCounts includes those subsets in input and output.
type Usage struct {
	TotalTokens       int64  `json:"totalTokens"`
	InputTokens       int64  `json:"inputTokens"`
	OutputTokens      int64  `json:"outputTokens"`
	ThoughtTokens     *int64 `json:"thoughtTokens,omitempty"`
	CachedReadTokens  *int64 `json:"cachedReadTokens,omitempty"`
	CachedWriteTokens *int64 `json:"cachedWriteTokens,omitempty"`
	Meta              Meta   `json:"_meta,omitempty"`
}

// TurnResult is how a turn ended.
type TurnResult struct {
	// ForkPoint is a backend history position. Only the connection's
	// opaque cursor ID crosses the ACP wire.
	ForkPoint  string `json:"-"`
	StopReason StopReason
	Usage      *Usage
}

type UnsupportedProtocolVersionErrorData struct {
	Requested ProtocolVersion   `json:"requested"`
	Supported []ProtocolVersion `json:"supported"`
	Meta      Meta              `json:"_meta,omitempty"`
}

type SessionNotFoundErrorData struct {
	SessionId SessionId `json:"sessionId"`
	Meta      Meta      `json:"_meta,omitempty"`
}
