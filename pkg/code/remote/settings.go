package remote

import (
	"cmp"
	"context"
	"encoding/json"
	"fmt"
	"maps"
	"slices"

	"github.com/adrianliechti/wingman-agent/pkg/code"
	"github.com/adrianliechti/wingman-agent/pkg/harness"
	"github.com/adrianliechti/wingman-agent/pkg/model"
	types "github.com/microsoft/agent-host-protocol/clients/go/ahptypes"
)

// property is a setting of a session, with the chat's value over the session's.
func (s *session) property(name string) (types.SessionConfigPropertySchema, json.RawMessage, bool) {
	var property types.SessionConfigPropertySchema
	var value json.RawMessage
	var known bool
	if s.state.Config != nil {
		property, known = s.state.Config.Schema.Properties[name]
		value = s.state.Config.Values[name]
	}
	if s.chat.Config != nil && s.chat.Config.Values[name] != nil {
		value = s.chat.Config.Values[name]
	}
	if value == nil && property.Default != nil {
		value = *property.Default
	}
	return property, value, known
}

func (s *session) setting(name string) string {
	_, value, _ := s.property(name)
	return text(value)
}

func text(value json.RawMessage) (result string) {
	_ = json.Unmarshal(value, &result)
	return result
}

func texts(values []json.RawMessage) []string {
	var result []string
	for _, value := range values {
		result = append(result, text(value))
	}
	return result
}

// catalogue describes the models of the agent. Caller holds a.mu.
func (a *Agent) catalogue() []types.SessionModelInfo {
	for _, info := range a.root.Agents {
		if info.Provider == a.config.Provider {
			return info.Models
		}
	}
	return nil
}

// Provider discovery changes the choices shown in every open session.
func (a *Agent) catalogueChanged() {
	a.mu.Lock()
	update := a.onUpdate
	ids := slices.Collect(maps.Keys(a.sessions))
	a.mu.Unlock()
	if update != nil {
		for _, id := range ids {
			update(id)
		}
	}
}

func (a *Agent) Models(id string) (available []model.Model, current string) {
	a.mu.Lock()
	defer a.mu.Unlock()
	s := a.sessions[id]
	if s == nil {
		return nil, ""
	}
	catalogue := a.catalogue()
	property, value, _ := s.property("model")
	// The built-in agent discovers its models asynchronously. A session's
	// schema is an opening snapshot, but the host advertises live updates.
	// Other providers can restrict model choices to a particular session.
	if len(catalogue) > 0 && (a.config.Provider == code.BuiltinAgentName || len(property.Enum) == 0) {
		for _, info := range catalogue {
			available = append(available, describeModel(info))
		}
		return available, text(value)
	}
	for i, id := range texts(property.Enum) {
		m := model.Model{ID: id, Name: id}
		if index := slices.IndexFunc(catalogue, func(info types.SessionModelInfo) bool { return info.Id == id }); index >= 0 {
			m = describeModel(catalogue[index])
		}
		if i < len(property.EnumLabels) {
			m.Name = cmp.Or(property.EnumLabels[i], m.Name)
		}
		available = append(available, m)
	}
	return available, text(value)
}

func describeModel(info types.SessionModelInfo) model.Model {
	m := model.Model{ID: info.Id, Name: cmp.Or(info.Name, info.Id)}
	if info.Vendor != nil {
		m.Namespace = *info.Vendor
	}
	if info.MaxContextWindow != nil {
		m.Context = int(*info.MaxContextWindow)
	}
	if info.MaxPromptTokens != nil {
		m.Input = int(*info.MaxPromptTokens)
	}
	if info.MaxOutputTokens != nil {
		m.Output = int(*info.MaxOutputTokens)
	}
	if info.ConfigSchema != nil {
		m.Efforts = texts(info.ConfigSchema.Properties["effort"].Enum)
	}
	return m
}

func (a *Agent) Effort(id string) (current string, options []string) {
	models, selected := a.Models(id)
	for _, m := range models {
		if m.ID == selected {
			options = m.Efforts
		}
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	if s := a.sessions[id]; s != nil {
		property, value, _ := s.property("effort")
		if current = text(value); len(options) == 0 {
			options = texts(property.Enum)
		}
	}
	return current, options
}

func (a *Agent) Modes(id string) (available []code.Mode, current string) {
	a.mu.Lock()
	defer a.mu.Unlock()
	s := a.sessions[id]
	if s == nil {
		return nil, ""
	}
	property, value, _ := s.property("mode")
	for i, id := range texts(property.Enum) {
		mode := code.Mode{ID: id, Name: id}
		if i < len(property.EnumLabels) {
			mode.Name = cmp.Or(property.EnumLabels[i], id)
		}
		if i < len(property.EnumDescriptions) {
			mode.Description = property.EnumDescriptions[i]
		}
		available = append(available, mode)
	}
	return available, text(value)
}

func (a *Agent) Unattended(id string) bool {
	return read(a, id, func(s *session) (enabled bool) {
		_, value, _ := s.property("unattended")
		_ = json.Unmarshal(value, &enabled)
		return enabled || s.setting("mode") == code.UnattendedModeID
	})
}

func (a *Agent) SetUnattended(ctx context.Context, id string, enabled bool) error {
	if read(a, id, func(s *session) bool { _, _, known := s.property("unattended"); return known }) {
		return a.configure(ctx, id, "unattended", enabled)
	}
	modes, current := a.Modes(id)
	wanted := code.UnattendedModeID
	if !enabled {
		wanted = code.AgentModeID
	}
	if current == wanted || !enabled && current != code.UnattendedModeID {
		return nil
	}
	if !slices.ContainsFunc(modes, func(mode code.Mode) bool { return mode.ID == wanted }) {
		return fmt.Errorf("agent %q cannot run without questions", a.Name())
	}
	return a.SetMode(ctx, id, wanted)
}

func (a *Agent) SetModel(ctx context.Context, id, value string) error {
	return a.configure(ctx, id, "model", value)
}

func (a *Agent) SetEffort(ctx context.Context, id, value string) error {
	return a.configure(ctx, id, "effort", value)
}

func (a *Agent) SetMode(ctx context.Context, id, value string) error {
	if _, current := a.Modes(id); current == value {
		return nil
	}
	return a.configure(ctx, id, "mode", value)
}

func (a *Agent) configure(ctx context.Context, id, name string, value any) error {
	data, err := json.Marshal(value)
	if err != nil {
		return err
	}
	chat := read(a, id, func(s *session) string { return s.chat.Resource })
	if chat == "" {
		return code.ErrSessionNotFound
	}
	return a.dispatch(ctx, chat, types.StateAction{Value: &types.ChatConfigChangedAction{
		Type: types.ActionTypeChatConfigChanged, Config: map[string]json.RawMessage{name: data},
	}})
}

// Usage counts output and cache reads over all turns; the context in use is the latest prompt.
func (a *Agent) Usage(id string) harness.Usage {
	a.mu.Lock()
	defer a.mu.Unlock()
	s := a.sessions[id]
	if s == nil {
		return harness.Usage{}
	}
	var usage harness.Usage
	used := s.setting("model")
	add := func(info *types.UsageInfo) {
		if info == nil {
			return
		}
		value := func(n *int64) int64 {
			if n == nil {
				return 0
			}
			return *n
		}
		usage.LastInputTokens = value(info.InputTokens)
		usage.InputTokens += value(info.InputTokens)
		usage.OutputTokens += value(info.OutputTokens)
		usage.CacheReadInputTokens += value(info.CacheReadTokens)
		if info.Model != nil {
			used = *info.Model
		}
	}
	for _, turn := range s.chat.Turns {
		add(turn.Usage)
	}
	if turn := s.chat.ActiveTurn; turn != nil {
		add(turn.Usage)
	}
	for _, info := range a.catalogue() {
		if info.Id == used && info.MaxContextWindow != nil {
			usage.ContextWindow = *info.MaxContextWindow
		}
	}
	return usage
}
