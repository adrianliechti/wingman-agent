package v1

import (
	"encoding/json"
	"maps"
	"slices"

	"github.com/google/uuid"

	"github.com/adrianliechti/wingman-agent/pkg/acp"
)

// The v1 shapes the adapter reads; content blocks are the same in v2.

type v1ConfigOption struct {
	ID           string          `json:"id"`
	Name         string          `json:"name"`
	Description  *string         `json:"description,omitempty"`
	Category     *string         `json:"category,omitempty"`
	Type         string          `json:"type"`
	CurrentValue json.RawMessage `json:"currentValue"`
	Options      []v1SelectEntry `json:"options,omitempty"`
}

// v1SelectEntry is a value or, when Group is set, a group of values.
type v1SelectEntry struct {
	Value       string          `json:"value"`
	Group       string          `json:"group"`
	Name        string          `json:"name"`
	Description *string         `json:"description,omitempty"`
	Options     []v1SelectEntry `json:"options,omitempty"`
}

type v1Session struct {
	SessionID     acp.SessionId    `json:"sessionId"`
	ConfigOptions []v1ConfigOption `json:"configOptions"`
	Modes         *struct {
		CurrentModeID  string `json:"currentModeId"`
		AvailableModes []struct {
			ID          string  `json:"id"`
			Name        string  `json:"name"`
			Description *string `json:"description"`
		} `json:"availableModes"`
	} `json:"modes"`
}

// modeOption makes a config option of the session's modes, as v2 has no other
// form for them. Agents that have both list the modes as an option already.
func (r v1Session) modeOption() *acp.SessionConfigOption {
	if r.Modes == nil || len(r.Modes.AvailableModes) == 0 || slices.ContainsFunc(r.ConfigOptions, func(o v1ConfigOption) bool {
		return o.ID == string(acp.ModeConfigID) || o.Category != nil && *o.Category == string(acp.SessionConfigOptionCategoryMode)
	}) {
		return nil
	}
	values := make(acp.SessionConfigSelectOptionsUngrouped, 0, len(r.Modes.AvailableModes))
	for _, m := range r.Modes.AvailableModes {
		values = append(values, acp.SessionConfigSelectOption{Value: acp.SessionConfigValueId(m.ID), Name: m.Name, Description: m.Description})
	}
	return &acp.SessionConfigOption{Select: &acp.SessionConfigOptionSelect{
		ConfigId: acp.ModeConfigID, Name: "Mode", Category: new(acp.SessionConfigOptionCategoryMode),
		CurrentValue: acp.SessionConfigValueId(r.Modes.CurrentModeID), Options: acp.SessionConfigSelectOptions{Ungrouped: &values},
	}}
}

type initializeResult struct {
	ProtocolVersion int `json:"protocolVersion"`
	Info            *struct {
		Name    string  `json:"name"`
		Title   *string `json:"title"`
		Version string  `json:"version"`
	} `json:"agentInfo"`
	Capabilities struct {
		LoadSession bool `json:"loadSession"`
		Prompt      struct {
			Image           bool `json:"image"`
			Audio           bool `json:"audio"`
			EmbeddedContext bool `json:"embeddedContext"`
		} `json:"promptCapabilities"`
		Mcp struct {
			Http bool `json:"http"`
		} `json:"mcpCapabilities"`
		Session struct {
			List                  *struct{} `json:"list"`
			Resume                *struct{} `json:"resume"`
			Close                 *struct{} `json:"close"`
			Fork                  *struct{} `json:"fork"`
			AdditionalDirectories *struct{} `json:"additionalDirectories"`
		} `json:"sessionCapabilities"`
		Auth struct {
			Logout *struct{} `json:"logout"`
		} `json:"auth"`
	} `json:"agentCapabilities"`
	AuthMethods []v1AuthMethod `json:"authMethods"`
}

type v1AuthMethod struct {
	ID          acp.AuthMethodId  `json:"id"`
	Type        string            `json:"type"`
	Name        string            `json:"name"`
	Description *string           `json:"description"`
	Args        []string          `json:"args"`
	Env         map[string]string `json:"env"`
	Meta        acp.Meta          `json:"_meta"`
}

// inTerminal reports a login that the user makes in a terminal, which the
// agent only takes up. Agents marked those in _meta before they had a type.
func (m v1AuthMethod) inTerminal() bool {
	return m.Type == "terminal" || m.Meta["terminal-auth"] != nil
}

func (r *initializeResult) assumeCapabilities() {
	c, yes := &r.Capabilities, &struct{}{}
	if s := c.Session; s.List != nil || s.Resume != nil || s.Close != nil || s.Fork != nil {
		return
	}
	c.LoadSession, c.Mcp.Http = true, true
	c.Prompt.Image, c.Prompt.Audio, c.Prompt.EmbeddedContext = true, true, true
	s := &c.Session
	s.List, s.Resume, s.Close, s.Fork, s.AdditionalDirectories = yes, yes, yes, yes, yes
}

// offer is the answer to initialize in v2.
func (r initializeResult) offer(name string) acp.InitializeResponse {
	capability := func(ok bool) *acp.Capability {
		if !ok {
			return nil
		}
		return &acp.Capability{}
	}
	caps := r.Capabilities
	response := acp.InitializeResponse{
		Info: acp.Implementation{Name: name, Version: "unknown"},
		Capabilities: &acp.AgentCapabilities{Session: &acp.SessionCapabilities{
			Prompt: &acp.PromptCapabilities{
				Image:           capability(caps.Prompt.Image),
				Audio:           capability(caps.Prompt.Audio),
				EmbeddedContext: capability(caps.Prompt.EmbeddedContext),
			},
			Mcp:                   &acp.McpCapabilities{Stdio: &acp.Capability{}, Http: capability(caps.Mcp.Http)},
			AdditionalDirectories: capability(caps.Session.AdditionalDirectories != nil),
			Fork:                  capability(caps.Session.Fork != nil),
		}},
	}
	if info := r.Info; info != nil {
		response.Info.Title = info.Title
		if info.Name != "" {
			response.Info.Name = info.Name
		}
		if info.Version != "" {
			response.Info.Version = info.Version
		}
	}
	for _, m := range r.AuthMethods {
		switch {
		case m.inTerminal():
			method := &acp.AuthMethodTerminal{MethodId: m.ID, Name: m.Name, Description: m.Description, Args: m.Args, Meta: m.Meta}
			for _, key := range slices.Sorted(maps.Keys(m.Env)) {
				method.Env = append(method.Env, acp.EnvVariable{Name: key, Value: m.Env[key]})
			}
			response.AuthMethods = append(response.AuthMethods, acp.AuthMethod{Terminal: method})
		case m.Type == "" || m.Type == "agent":
			response.AuthMethods = append(response.AuthMethods, acp.AuthMethod{Agent: &acp.AuthMethodAgent{MethodId: m.ID, Name: m.Name, Description: m.Description, Meta: m.Meta}})
		}
	}
	return response
}

type v1Usage struct {
	InputTokens       int64  `json:"inputTokens"`
	OutputTokens      int64  `json:"outputTokens"`
	TotalTokens       int64  `json:"totalTokens"`
	ThoughtTokens     *int64 `json:"thoughtTokens"`
	CachedReadTokens  *int64 `json:"cachedReadTokens"`
	CachedWriteTokens *int64 `json:"cachedWriteTokens"`
}

type v1Update struct {
	SessionUpdate string `json:"sessionUpdate"`

	Content   json.RawMessage `json:"content"`
	MessageID string          `json:"messageId"`

	ToolCallID acp.ToolCallId         `json:"toolCallId"`
	Name       *string                `json:"name"`
	Title      json.RawMessage        `json:"title"`
	Kind       *acp.ToolKind          `json:"kind"`
	Status     *acp.ToolCallStatus    `json:"status"`
	Locations  []acp.ToolCallLocation `json:"locations"`
	RawInput   json.RawMessage        `json:"rawInput"`
	RawOutput  json.RawMessage        `json:"rawOutput"`

	Entries           []acp.PlanEntry  `json:"entries"`
	AvailableCommands []v1Command      `json:"availableCommands"`
	ConfigOptions     []v1ConfigOption `json:"configOptions"`
	CurrentModeID     string           `json:"currentModeId"`

	Used      *int64          `json:"used"`
	Size      *int64          `json:"size"`
	Cost      *acp.Cost       `json:"cost"`
	UpdatedAt json.RawMessage `json:"updatedAt"`
}

type v1Command struct {
	Name        string `json:"name"`
	Description string `json:"description"`
	Input       *struct {
		Hint string `json:"hint"`
	} `json:"input"`
}

type v1ToolContent struct {
	Type       string          `json:"type"`
	Content    json.RawMessage `json:"content"`
	Path       string          `json:"path"`
	OldText    *string         `json:"oldText"`
	NewText    string          `json:"newText"`
	TerminalID acp.TerminalId  `json:"terminalId"`
}

type v1McpServer struct {
	Type    string            `json:"type,omitempty"`
	Name    string            `json:"name"`
	Command string            `json:"command,omitempty"`
	Args    []string          `json:"args"`
	Env     []acp.EnvVariable `json:"env"`
	URL     string            `json:"url,omitempty"`
	Headers []acp.HttpHeader  `json:"headers"`
}

func configOptions(options []v1ConfigOption) []acp.SessionConfigOption {
	out := make([]acp.SessionConfigOption, 0, len(options))
	var mode *acp.SessionConfigOption
	for _, o := range options {
		var option acp.SessionConfigOption
		var category *acp.SessionConfigOptionCategory
		if o.Category != nil {
			c := acp.SessionConfigOptionCategory(*o.Category)
			category = &c
		}
		switch o.Type {
		case "select":
			var current string
			if json.Unmarshal(o.CurrentValue, &current) != nil {
				continue
			}
			option.Select = &acp.SessionConfigOptionSelect{
				ConfigId: acp.SessionConfigId(o.ID), Name: o.Name, Description: o.Description, Category: category,
				CurrentValue: acp.SessionConfigValueId(current), Options: selectOptions(o.Options),
			}
		case "boolean":
			var current bool
			if json.Unmarshal(o.CurrentValue, &current) != nil {
				continue
			}
			option.Boolean = &acp.SessionConfigOptionBoolean{
				ConfigId: acp.SessionConfigId(o.ID), Name: o.Name, Description: o.Description, Category: category, CurrentValue: current,
			}
		default:
			continue
		}
		if acp.SessionConfigId(o.ID) == acp.ModeConfigID {
			mode = &option
			continue
		}
		out = append(out, option)
	}
	// v2 clients find the mode last.
	if mode != nil {
		out = append(out, *mode)
	}
	return out
}

func selectOptions(entries []v1SelectEntry) acp.SessionConfigSelectOptions {
	values := func(entries []v1SelectEntry) []acp.SessionConfigSelectOption {
		out := make([]acp.SessionConfigSelectOption, 0, len(entries))
		for _, e := range entries {
			out = append(out, acp.SessionConfigSelectOption{Value: acp.SessionConfigValueId(e.Value), Name: e.Name, Description: e.Description})
		}
		return out
	}
	if len(entries) > 0 && entries[0].Group != "" {
		groups := make(acp.SessionConfigSelectOptionsGrouped, 0, len(entries))
		for _, e := range entries {
			groups = append(groups, acp.SessionConfigSelectGroup{GroupId: acp.SessionConfigGroupId(e.Group), Name: e.Name, Options: values(e.Options)})
		}
		return acp.SessionConfigSelectOptions{Grouped: &groups}
	}
	flat := acp.SessionConfigSelectOptionsUngrouped(values(entries))
	return acp.SessionConfigSelectOptions{Ungrouped: &flat}
}

// withMode returns options with the mode set to id.
func withMode(options []acp.SessionConfigOption, id string) []acp.SessionConfigOption {
	out := make([]acp.SessionConfigOption, len(options))
	copy(out, options)
	for i, o := range out {
		if o.Select != nil && o.Select.ConfigId == acp.ModeConfigID {
			s := *o.Select
			s.CurrentValue = acp.SessionConfigValueId(id)
			out[i] = acp.SessionConfigOption{Select: &s}
		}
	}
	return out
}

// messageID turns step keys such as step-3 into UUIDs that are stable across loads.
func messageID(sid acp.SessionId, kind, id string) acp.MessageId {
	if id == "" {
		return ""
	}
	if _, err := uuid.Parse(id); err == nil {
		return acp.MessageId(id)
	}
	return acp.MessageId(uuid.NewSHA1(uuid.NameSpaceOID, []byte(string(sid)+"/"+kind+"/"+id)).String())
}

// sessionUpdate reports false for kinds it drops or leaves to the caller.
func sessionUpdate(sid acp.SessionId, u v1Update) (acp.SessionUpdate, bool) {
	switch u.SessionUpdate {
	case "user_message_chunk", "agent_message_chunk", "agent_thought_chunk":
		var block acp.ContentBlock
		if json.Unmarshal(u.Content, &block) != nil {
			return acp.SessionUpdate{}, false
		}
		chunk := &acp.ContentChunk{MessageId: messageID(sid, u.SessionUpdate, u.MessageID), Content: block}
		switch u.SessionUpdate {
		case "user_message_chunk":
			return acp.SessionUpdate{UserMessageChunk: chunk}, true
		case "agent_message_chunk":
			return acp.SessionUpdate{AgentMessageChunk: chunk}, true
		}
		return acp.SessionUpdate{AgentThoughtChunk: chunk}, true

	case "tool_call":
		call := toolCall(u)
		return acp.SessionUpdate{ToolCall: &call}, true

	case "tool_call_update":
		update := toolCallUpdate(u)
		return acp.SessionUpdate{ToolCallUpdate: &update}, true

	case "plan":
		return acp.UpdatePlan(u.Entries...), true

	case "available_commands_update":
		commands := make([]acp.AvailableCommand, 0, len(u.AvailableCommands))
		for _, c := range u.AvailableCommands {
			command := acp.AvailableCommand{Name: c.Name, Description: c.Description}
			if c.Input != nil {
				command.Input = &acp.AvailableCommandInput{Text: &acp.TextCommandInput{Hint: c.Input.Hint}}
			}
			commands = append(commands, command)
		}
		return acp.UpdateAvailableCommands(commands), true

	case "config_option_update":
		return acp.SessionUpdate{ConfigOptionUpdate: &acp.ConfigOptionUpdate{ConfigOptions: configOptions(u.ConfigOptions)}}, true

	case "usage_update":
		usage := &acp.UsageUpdate{Used: acp.PatchFromPtr(u.Used), Size: acp.PatchFromPtr(u.Size), Cost: acp.PatchFromPtr(u.Cost)}
		return acp.SessionUpdate{UsageUpdate: usage}, true

	case "session_info_update":
		info := &acp.SessionInfoUpdate{Title: patchString(u.Title), UpdatedAt: patchString(u.UpdatedAt)}
		return acp.SessionUpdate{SessionInfoUpdate: info}, true
	}
	return acp.SessionUpdate{}, false
}

func toolCall(u v1Update) acp.ToolCall {
	call := acp.ToolCall{
		ToolCallId: u.ToolCallID,
		Name:       u.Name,
		Status:     acp.ToolCallStatusPending,
		Content:    toolContent(u.Content),
		Locations:  u.Locations,
		RawInput:   present(u.RawInput),
		RawOutput:  present(u.RawOutput),
	}
	if title, ok := patchString(u.Title).Value(); ok {
		call.Title = title
	}
	if call.Title == "" && u.Name != nil {
		call.Title = *u.Name
	}
	if call.Title == "" {
		call.Title = "Tool call"
	}
	if u.Kind != nil {
		call.Kind = *u.Kind
	}
	if u.Status != nil {
		call.Status = *u.Status
	}
	return call
}

func toolCallUpdate(u v1Update) acp.ToolCallUpdate {
	update := acp.ToolCallUpdate{ToolCallId: u.ToolCallID, Name: acp.PatchFromPtr(u.Name), Kind: acp.PatchFromPtr(u.Kind), Status: acp.PatchFromPtr(u.Status)}
	if title, ok := patchString(u.Title).Value(); ok && title != "" {
		update.Title = acp.PatchSet(title)
	}
	if present(u.Content) != nil {
		update.Content = acp.PatchSet(toolContent(u.Content))
	}
	if u.Locations != nil {
		update.Locations = acp.PatchSet(u.Locations)
	}
	if raw := present(u.RawInput); raw != nil {
		update.RawInput = acp.PatchSet(raw)
	}
	if raw := present(u.RawOutput); raw != nil {
		update.RawOutput = acp.PatchSet(raw)
	}
	return update
}

func toolContent(raw json.RawMessage) []acp.ToolCallContent {
	var items []v1ToolContent
	if json.Unmarshal(raw, &items) != nil {
		return nil
	}
	out := make([]acp.ToolCallContent, 0, len(items))
	for _, item := range items {
		switch item.Type {
		case "content":
			var block acp.ContentBlock
			if json.Unmarshal(item.Content, &block) == nil {
				out = append(out, acp.ToolContent(block))
			}
		case "diff":
			if item.OldText != nil {
				out = append(out, acp.ToolDiffContent(item.Path, item.NewText, *item.OldText))
			} else {
				out = append(out, acp.ToolDiffContent(item.Path, item.NewText))
			}
		case "terminal":
			out = append(out, acp.ToolCallContent{Terminal: &acp.ToolCallContentTerminal{TerminalId: item.TerminalID}})
		}
	}
	return out
}

// usage counts input, output, thought and cached tokens apart. In v1, agents
// differ in what they count as input and output, which their total tells:
// Copilot's input includes the cached tokens, and Antigravity's output the
// thoughts, but not in its total.
func usage(u *v1Usage) *acp.Usage {
	if u == nil {
		return nil
	}
	out := &acp.Usage{
		InputTokens:       u.InputTokens,
		OutputTokens:      u.OutputTokens,
		ThoughtTokens:     u.ThoughtTokens,
		CachedReadTokens:  u.CachedReadTokens,
		CachedWriteTokens: u.CachedWriteTokens,
	}
	count := func(n *int64) int64 {
		if n == nil {
			return 0
		}
		return *n
	}
	thoughts := count(u.ThoughtTokens)
	cached := count(u.CachedReadTokens) + count(u.CachedWriteTokens)
	if u.TotalTokens != u.InputTokens+u.OutputTokens+thoughts+cached {
		if u.TotalTokens == u.InputTokens+u.OutputTokens || u.TotalTokens == u.InputTokens+u.OutputTokens+thoughts {
			out.InputTokens = max(0, u.InputTokens-cached)
		}
		if u.TotalTokens != u.InputTokens+u.OutputTokens+thoughts {
			out.OutputTokens = max(0, u.OutputTokens-thoughts)
		}
	}
	out.TotalTokens = out.InputTokens + out.OutputTokens + thoughts + cached
	return out
}

func mcpServers(servers []acp.McpServer) []v1McpServer {
	out := make([]v1McpServer, 0, len(servers))
	for _, s := range servers {
		switch {
		case s.Stdio != nil:
			out = append(out, v1McpServer{Name: s.Stdio.Name, Command: s.Stdio.Command, Args: nonNil(s.Stdio.Args), Env: nonNil(s.Stdio.Env)})
		case s.Http != nil:
			out = append(out, v1McpServer{Type: "http", Name: s.Http.Name, URL: s.Http.Url, Headers: nonNil(s.Http.Headers)})
		}
	}
	return out
}

func nonNil[T any](s []T) []T {
	if s == nil {
		return []T{}
	}
	return s
}

func present(raw json.RawMessage) json.RawMessage {
	if len(raw) == 0 || string(raw) == "null" {
		return nil
	}
	return raw
}

// patchString reads a field that may be absent, null or a string.
func patchString(raw json.RawMessage) acp.Patch[string] {
	if len(raw) == 0 {
		return acp.Patch[string]{}
	}
	var s *string
	if json.Unmarshal(raw, &s) != nil {
		return acp.Patch[string]{}
	}
	if s == nil {
		return acp.PatchNull[string]()
	}
	return acp.PatchSet(*s)
}
