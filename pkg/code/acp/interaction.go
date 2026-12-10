package acp

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"maps"
	"slices"
	"strings"

	"github.com/adrianliechti/wingman-agent/pkg/acp"
	"github.com/adrianliechti/wingman-agent/pkg/code"
	"github.com/adrianliechti/wingman-agent/pkg/harness/tool"
)

// RequestPermission asks the user to decide on something the agent is about
// to do, by choosing one of its options.
func (a *Agent) RequestPermission(ctx context.Context, p acp.RequestPermissionRequest) (acp.RequestPermissionResponse, error) {
	cancelled := acp.RequestPermissionResponse{Outcome: acp.NewRequestPermissionOutcomeCancelled()}
	sid := string(p.SessionId)
	ctx, release := a.interactionContext(ctx, sid)
	defer release()
	if ctx.Err() != nil {
		return cancelled, nil
	}
	if len(p.Options) == 0 {
		return cancelled, nil
	}
	selected := func(id acp.PermissionOptionId) acp.RequestPermissionResponse {
		if ctx.Err() != nil {
			return cancelled
		}
		return acp.RequestPermissionResponse{Outcome: acp.NewRequestPermissionOutcomeSelected(id)}
	}
	if sess := a.session(sid); sess != nil && sess.modeID() == code.UnattendedModeID {
		if opt := pickPermissionOption(p.Options, true); opt != nil {
			return selected(opt.OptionId), nil
		}
		return cancelled, nil
	}

	ui := a.currentUI()
	if ui == nil {
		if opt := pickPermissionOption(p.Options, false); opt != nil {
			return selected(opt.OptionId), nil
		}
		return cancelled, nil
	}

	// Preferred: a strict single-choice elicitation so the user can pick any
	// of the offered options (answers, always-allow scopes, selects) instead
	// of a yes/no collapse.
	names := make([]string, len(p.Options))
	descriptions := make([]string, len(p.Options))
	hasDescription := false
	for i, o := range p.Options {
		names[i] = o.Name
		descriptions[i] = permissionOptionDescription(o.Meta)
		hasDescription = hasDescription || descriptions[i] != ""
	}
	if !hasDescription {
		descriptions = nil
	}
	message := permissionMessage(p)
	res, err := acp.Call(ctx, func() (tool.ElicitResult, error) {
		return ui.Elicit(code.WithSessionID(ctx, sid), tool.ElicitRequest{
			Message: message,
			Fields: []tool.ElicitField{{
				Name:             "choice",
				Type:             "string",
				Required:         true,
				Enum:             names,
				EnumDescriptions: descriptions,
				Strict:           true,
			}},
		})
	})
	if err == nil {
		switch res.Action {
		case tool.ElicitAccept:
			if choice, ok := res.Content["choice"].(string); ok {
				for i := range p.Options {
					if p.Options[i].Name == choice {
						return selected(p.Options[i].OptionId), nil
					}
				}
			}
			return cancelled, nil
		case tool.ElicitDecline:
			if opt := pickPermissionOption(p.Options, false); opt != nil {
				return selected(opt.OptionId), nil
			}
			return cancelled, nil
		default:
			return cancelled, nil
		}
	}

	if ctx.Err() != nil || errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
		return cancelled, nil
	}
	ok, err := acp.Call(ctx, func() (bool, error) {
		return ui.Confirm(code.WithSessionID(ctx, sid), message)
	})
	if err != nil {
		return cancelled, nil
	}
	if ok {
		if opt := pickPermissionOption(p.Options, true); opt != nil {
			return selected(opt.OptionId), nil
		}
		return selected(p.Options[0].OptionId), nil
	}
	if opt := pickPermissionOption(p.Options, false); opt != nil {
		return selected(opt.OptionId), nil
	}
	return cancelled, nil
}

func pickPermissionOption(opts []acp.PermissionOption, allow bool) *acp.PermissionOption {
	want := []acp.PermissionOptionKind{acp.PermissionOptionKindRejectOnce, acp.PermissionOptionKindRejectAlways}
	if allow {
		want = []acp.PermissionOptionKind{acp.PermissionOptionKindAllowOnce, acp.PermissionOptionKindAllowAlways}
	}
	for _, k := range want {
		for i := range opts {
			if opts[i].Kind == k {
				return &opts[i]
			}
		}
	}
	return nil
}

// metaField returns the field of a _meta object that Wingman's agents call
// name. An agent may write it under a namespace, as in "example.com/name".
func metaField(meta acp.Meta, name string) any {
	if value, ok := meta[name]; ok {
		return value
	}
	for _, key := range slices.Sorted(maps.Keys(meta)) {
		if _, local, ok := strings.Cut(key, "/"); ok && local == name {
			return meta[key]
		}
	}
	return nil
}

// permissionOptionDescription says what choosing an option changes for later
// requests, as an agent describes it in the option's metadata.
func permissionOptionDescription(meta acp.Meta) string {
	permission, _ := metaField(meta, "permission").(map[string]any)
	if permission == nil {
		return ""
	}
	var changes []any
	switch value := permission["changes"].(type) {
	case []any:
		changes = value
	case []map[string]any:
		changes = make([]any, len(value))
		for i := range value {
			changes[i] = value[i]
		}
	}
	seen := map[string]bool{}
	var descriptions []string
	for _, raw := range changes {
		change, _ := raw.(map[string]any)
		description, _ := change["description"].(string)
		description = strings.TrimSpace(description)
		if description != "" && !seen[description] {
			seen[description] = true
			descriptions = append(descriptions, description)
		}
	}
	return strings.Join(descriptions, "; ")
}

// permissionMessage is what the user is asked: the request's title and
// description, and what its subject is about to run or change. A request
// without a subject is a question of its own.
func permissionMessage(p acp.RequestPermissionRequest) string {
	var call acp.ToolCallUpdate
	command := ""
	if subject := p.Subject; subject != nil {
		switch {
		case subject.ToolCall != nil:
			call = subject.ToolCall.ToolCall
			// Agents name the command a shell tool runs in its input.
			var input struct {
				Command string `json:"command"`
			}
			if raw, ok := call.RawInput.Value(); ok && json.Unmarshal(raw, &input) == nil {
				command = input.Command
			}
		case subject.Command != nil:
			command = subject.Command.Command
		}
	}

	var parts []string
	if title := cmp.Or(p.Title, deref(call.Title.Ptr())); title != "" {
		parts = append(parts, title)
	}
	if description := deref(p.Description); description != "" {
		parts = append(parts, description)
	}
	if command != "" {
		parts = append(parts, "$ "+command)
	}
	content, _ := call.Content.Value()
	if text := toolCallContentText(content); text != "" {
		parts = append(parts, text)
	}
	if len(parts) == 0 {
		return "Allow this action?"
	}
	return strings.Join(parts, "\n\n")
}

// CreateElicitation asks the user for input through a form. Wingman
// advertises no other kind of elicitation.
func (a *Agent) CreateElicitation(ctx context.Context, p acp.CreateElicitationRequest) (acp.CreateElicitationResponse, error) {
	cancel := acp.CreateElicitationResponse{Cancel: &acp.CreateElicitationCancel{}}
	if p.Form == nil {
		return cancel, nil
	}
	sid := string(p.SessionId())
	if sid != "" && a.session(sid) == nil {
		return cancel, nil
	}
	if sid == "" && p.Form.Request == nil {
		sid = a.activeSessionID()
	}
	ctx, release := a.interactionContext(ctx, sid)
	defer release()
	if ctx.Err() != nil {
		return cancel, nil
	}
	if sid != "" {
		ctx = code.WithSessionID(ctx, sid)
	}
	req := tool.ElicitRequest{
		Message: p.Form.Message,
		Fields:  elicitFieldsFromSchema(p.Form.RequestedSchema),
	}
	if sess := a.session(sid); sess != nil && sess.modeID() == code.UnattendedModeID {
		return elicitationResponse(code.UnattendedElicitation(req)), nil
	}

	ui := a.currentUI()
	if ui == nil {
		return acp.CreateElicitationResponse{Decline: &acp.CreateElicitationDecline{}}, nil
	}
	res, err := acp.Call(ctx, func() (tool.ElicitResult, error) {
		return ui.Elicit(ctx, req)
	})
	if err != nil {
		return cancel, nil
	}
	return elicitationResponse(res), nil
}

func elicitationResponse(res tool.ElicitResult) acp.CreateElicitationResponse {
	switch res.Action {
	case tool.ElicitAccept:
		// A UI answers with plain values, of whatever Go type it holds them
		// in. Their JSON form says which kind of form value each is.
		content := map[string]acp.ElicitationContentValue{}
		if res.Content != nil {
			data, err := json.Marshal(res.Content)
			if err == nil {
				err = json.Unmarshal(data, &content)
			}
			if err != nil {
				return acp.CreateElicitationResponse{Cancel: &acp.CreateElicitationCancel{}}
			}
		}
		return acp.CreateElicitationResponse{Accept: &acp.CreateElicitationAccept{Content: content}}
	case tool.ElicitDecline:
		return acp.CreateElicitationResponse{Decline: &acp.CreateElicitationDecline{}}
	}
	return acp.CreateElicitationResponse{Cancel: &acp.CreateElicitationCancel{}}
}

// activeSessionID is the session with a running turn, when there is exactly one.
func (a *Agent) activeSessionID() string {
	a.mu.Lock()
	ids := make([]string, 0, len(a.sessions))
	states := make([]*sessionState, 0, len(a.sessions))
	for sid, sess := range a.sessions {
		ids = append(ids, sid)
		states = append(states, sess)
	}
	a.mu.Unlock()

	active := ""
	for i, sess := range states {
		sess.mu.Lock()
		inflight := sess.inflight != nil
		sess.mu.Unlock()
		if inflight {
			if active != "" {
				return ""
			}
			active = ids[i]
		}
	}
	return active
}

// elicitFieldsFromSchema lists the fields of a form in the order of their names.
func elicitFieldsFromSchema(schema acp.ElicitationSchema) []tool.ElicitField {
	fields := make([]tool.ElicitField, 0, len(schema.Properties))
	for _, name := range slices.Sorted(maps.Keys(schema.Properties)) {
		field := elicitField(schema.Properties[name])
		field.Name = name
		field.Required = slices.Contains(schema.Required, name)
		fields = append(fields, field)
	}
	return fields
}

// elicitField converts one property of a form. A property of a type the
// protocol does not define is asked as free text.
func elicitField(property acp.ElicitationPropertySchema) tool.ElicitField {
	var field tool.ElicitField
	var meta acp.Meta
	describe := func(typ string, title, description *string, m acp.Meta) {
		field.Type, field.Title, field.Description, meta = typ, deref(title), deref(description), m
	}
	choose := func(values, descriptions []string) {
		if len(values) > 0 {
			field.Enum, field.EnumDescriptions, field.Strict = values, descriptions, true
		}
	}
	switch {
	case property.String != nil:
		p := property.String
		describe("string", p.Title, p.Description, p.Meta)
		if p.Default != nil {
			field.Default = *p.Default
		}
		if len(p.OneOf) > 0 {
			choose(enumOptions(p.OneOf))
		} else {
			choose(p.Enum, nil)
		}
	case property.Number != nil:
		p := property.Number
		describe("number", p.Title, p.Description, p.Meta)
		if p.Default != nil {
			field.Default = *p.Default
		}
	case property.Integer != nil:
		p := property.Integer
		describe("integer", p.Title, p.Description, p.Meta)
		if p.Default != nil {
			// UIs hold every number as a float.
			field.Default = float64(*p.Default)
		}
	case property.Boolean != nil:
		p := property.Boolean
		describe("boolean", p.Title, p.Description, p.Meta)
		if p.Default != nil {
			field.Default = *p.Default
		}
	case property.Array != nil:
		// A list of strings is a choice of several values.
		p := property.Array
		describe("string", p.Title, p.Description, p.Meta)
		field.Multiple = true
		if p.Default != nil {
			field.Default = p.Default
		}
		switch {
		case p.Items.Titled != nil:
			choose(enumOptions(p.Items.Titled.AnyOf))
		case p.Items.String != nil:
			choose(p.Items.String.Enum, nil)
		}
	}
	// The free-text companion of a choice: a UI offers it as the choice's
	// "Other" answer.
	if answer, ok := metaField(meta, "customAnswerFor").(string); ok {
		field.CustomAnswerFor = answer
	} else if wingman, ok := metaField(meta, "wingman").(map[string]any); ok {
		field.CustomAnswerFor, _ = wingman["customAnswerFor"].(string)
	}
	return field
}

// enumOptions lists the values of a choice, and their descriptions when one
// of them has any.
func enumOptions(options []acp.EnumOption) (values, descriptions []string) {
	hasDescription := false
	for _, option := range options {
		value := cmp.Or(option.Const, option.Title)
		if value == "" {
			continue
		}
		description := deref(option.Description)
		values = append(values, value)
		descriptions = append(descriptions, description)
		hasDescription = hasDescription || description != ""
	}
	if !hasDescription {
		descriptions = nil
	}
	return values, descriptions
}
