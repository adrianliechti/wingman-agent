package remote

import (
	"cmp"
	"context"
	"fmt"
	"slices"

	"github.com/adrianliechti/wingman-agent/pkg/code"
	"github.com/adrianliechti/wingman-agent/pkg/harness/tool"
	types "github.com/microsoft/agent-host-protocol/clients/go/ahptypes"
)

// prompt is an approval or a question the host waits for. Any device can
// answer it, which ends it on the others.
type prompt struct {
	turn     string // of an approval
	approval *types.ToolCallPendingConfirmationState
	question *types.ChatInputRequest

	cancel context.CancelFunc
}

func (s *session) openPrompts() map[string]*prompt {
	open := map[string]*prompt{}
	if turn := s.chat.ActiveTurn; turn != nil {
		for _, part := range turn.ResponseParts {
			switch p := part.Value.(type) {
			case *types.ToolCallResponsePart:
				if call, ok := p.ToolCall.Value.(*types.ToolCallPendingConfirmationState); ok {
					open[call.ToolCallId] = &prompt{turn: turn.Id, approval: new(*call)}
				}
			case *types.InputRequestResponsePart:
				if p.Response == nil {
					open[p.Request.Id] = &prompt{question: new(p.Request)}
				}
			}
		}
	}
	for _, need := range s.state.InputNeeded {
		if input, ok := need.Value.(*types.SessionChatInputRequest); ok && input.Chat == s.chat.Resource && open[input.Request.Id] == nil {
			open[input.Request.Id] = &prompt{question: new(input.Request)}
		}
	}
	return open
}

func (a *Agent) askPrompts(s *session) {
	a.mu.Lock()
	defer a.mu.Unlock()
	open := s.openPrompts()
	for id, p := range s.prompts {
		if open[id] == nil {
			p.cancel()
			delete(s.prompts, id)
		}
	}
	ui := a.ui
	if ui == nil && !s.runs(s.streaming) {
		return // no one is here to ask, but whoever started the turn may answer
	}
	for id, p := range open {
		if s.prompts[id] != nil {
			continue
		}
		ctx, cancel := context.WithCancel(code.WithSessionID(a.ctx, s.id))
		p.cancel = cancel
		s.prompts[id] = p
		a.work.Go(func() {
			defer cancel()
			action, err := p.ask(ctx, ui)
			if err == nil {
				err = a.deliver(ctx, s, action)
			}
			a.mu.Lock()
			if err != nil && s.prompts[id] == p {
				delete(s.prompts, id) // so that the next change asks again
			}
			a.mu.Unlock()
		})
	}
}

// Show asks the UI, which now shows the session, what its host waits for.
func (a *Agent) Show(id string) {
	a.mu.Lock()
	s := a.sessions[id]
	if s != nil {
		for id, p := range s.prompts {
			p.cancel()
			delete(s.prompts, id)
		}
	}
	a.mu.Unlock()
	if s != nil {
		a.askPrompts(s)
	}
}

func (p *prompt) ask(ctx context.Context, ui code.UI) (types.StateAction, error) {
	if p.approval != nil {
		approved := false
		if ui != nil {
			var err error
			if approved, err = ui.Confirm(ctx, p.approval.InvocationMessage.AsText()); err != nil {
				return types.StateAction{}, err
			}
		}
		action := &types.ChatToolCallConfirmedAction{Type: types.ActionTypeChatToolCallConfirmed, TurnId: p.turn, ToolCallId: p.approval.ToolCallId, Approved: approved}
		kind := types.ConfirmationOptionKindDeny
		if approved {
			kind = types.ConfirmationOptionKindApprove
			action.Confirmed = new(types.ToolCallConfirmationReasonUserAction)
		} else {
			action.Reason = new(types.ToolCallCancellationReasonDenied)
		}
		if i := slices.IndexFunc(p.approval.Options, func(o types.ConfirmationOption) bool { return o.Kind == kind }); i >= 0 {
			action.SelectedOptionId = &p.approval.Options[i].Id
		}
		return types.StateAction{Value: action}, nil
	}
	result := tool.ElicitResult{Action: tool.ElicitDecline}
	if ui != nil {
		request := tool.ElicitRequest{}
		if p.question.Message != nil {
			request.Message = *p.question.Message
		}
		for _, question := range p.question.Questions {
			if field, ok := questionField(question); ok {
				request.Fields = append(request.Fields, field)
			}
		}
		var err error
		if result, err = ui.Elicit(ctx, request); err != nil {
			return types.StateAction{}, err
		}
	}
	action := &types.ChatInputCompletedAction{Type: types.ActionTypeChatInputCompleted, RequestId: p.question.Id, Response: types.ChatInputResponseKind(result.Action)}
	if result.Action == tool.ElicitAccept {
		action.Answers = map[string]types.ChatInputAnswer{}
		for _, question := range p.question.Questions {
			if name, answer, ok := questionAnswer(question, result.Content); ok {
				action.Answers[name] = types.ChatInputAnswer{Value: &types.ChatInputAnswered{State: types.ChatInputAnswerStateSubmitted, Value: answer}}
			}
		}
	}
	return types.StateAction{Value: action}, nil
}

func questionField(question types.ChatInputQuestion) (tool.ElicitField, bool) {
	field := func(id string, title *string, message string, required *bool, kind string) tool.ElicitField {
		f := tool.ElicitField{Name: id, Description: message, Type: kind, Required: required != nil && *required}
		if title != nil {
			f.Title = *title
		}
		if f.Description == cmp.Or(f.Title, f.Name) {
			f.Description = "" // the host repeats the title where a question has no text
		}
		return f
	}
	choices := func(f tool.ElicitField, options []types.ChatInputOption, freeform *bool) (tool.ElicitField, []string) {
		var recommended []string
		for _, option := range options {
			description := ""
			if option.Description != nil {
				description = *option.Description
			}
			f.Enum = append(f.Enum, option.Id)
			f.EnumDescriptions = append(f.EnumDescriptions, description)
			if option.Recommended != nil && *option.Recommended {
				recommended = append(recommended, option.Id)
			}
		}
		f.Strict = freeform == nil || !*freeform
		return f, recommended
	}
	switch q := question.Value.(type) {
	case *types.ChatInputTextQuestion:
		f := field(q.Id, q.Title, q.Message, q.Required, "string")
		if q.DefaultValue != nil {
			f.Default = *q.DefaultValue
		}
		return f, true
	case *types.ChatInputNumberQuestion:
		f := field(q.Id, q.Title, q.Message, q.Required, cmp.Or(string(q.Kind), "number"))
		if q.DefaultValue != nil {
			f.Default = *q.DefaultValue
		}
		return f, true
	case *types.ChatInputBooleanQuestion:
		f := field(q.Id, q.Title, q.Message, q.Required, "boolean")
		if q.DefaultValue != nil {
			f.Default = *q.DefaultValue
		}
		return f, true
	case *types.ChatInputSingleSelectQuestion:
		f, recommended := choices(field(q.Id, q.Title, q.Message, q.Required, "string"), q.Options, q.AllowFreeformInput)
		if len(recommended) > 0 {
			f.Default = recommended[0]
		}
		return f, true
	case *types.ChatInputMultiSelectQuestion:
		f, recommended := choices(field(q.Id, q.Title, q.Message, q.Required, "string"), q.Options, q.AllowFreeformInput)
		f.Multiple = true
		if len(recommended) > 0 {
			f.Default = recommended
		}
		return f, true
	}
	return tool.ElicitField{}, false
}

func questionAnswer(question types.ChatInputQuestion, content map[string]any) (string, types.ChatInputAnswerValue, bool) {
	// An answer of its own joins the choices as free text.
	split := func(options []types.ChatInputOption, values []string) (chosen, free []string) {
		chosen = []string{}
		for _, value := range values {
			if slices.ContainsFunc(options, func(o types.ChatInputOption) bool { return o.Id == value }) {
				chosen = append(chosen, value)
			} else {
				free = append(free, value)
			}
		}
		return chosen, free
	}
	switch q := question.Value.(type) {
	case *types.ChatInputTextQuestion:
		value, ok := content[q.Id]
		return q.Id, types.ChatInputAnswerValue{Value: &types.ChatInputTextAnswerValue{Kind: types.ChatInputAnswerValueKindText, Value: fmt.Sprint(value)}}, ok
	case *types.ChatInputNumberQuestion:
		var number float64
		switch value := content[q.Id].(type) {
		case float64:
			number = value
		case int64:
			number = float64(value)
		case int:
			number = float64(value)
		default:
			return q.Id, types.ChatInputAnswerValue{}, false
		}
		return q.Id, types.ChatInputAnswerValue{Value: &types.ChatInputNumberAnswerValue{Kind: types.ChatInputAnswerValueKindNumber, Value: number}}, true
	case *types.ChatInputBooleanQuestion:
		value, ok := content[q.Id].(bool)
		return q.Id, types.ChatInputAnswerValue{Value: &types.ChatInputBooleanAnswerValue{Kind: types.ChatInputAnswerValueKindBoolean, Value: value}}, ok
	case *types.ChatInputSingleSelectQuestion:
		value, ok := content[q.Id].(string)
		chosen, free := split(q.Options, []string{value})
		answer := &types.ChatInputSelectedAnswerValue{Kind: types.ChatInputAnswerValueKindSelected, FreeformValues: free}
		if len(chosen) > 0 {
			answer.Value = chosen[0]
		}
		return q.Id, types.ChatInputAnswerValue{Value: answer}, ok
	case *types.ChatInputMultiSelectQuestion:
		var values []string
		switch value := content[q.Id].(type) {
		case []string:
			values = value
		case string:
			values = []string{value}
		case []any:
			for _, item := range value {
				values = append(values, fmt.Sprint(item))
			}
		default:
			return q.Id, types.ChatInputAnswerValue{}, false
		}
		chosen, free := split(q.Options, values)
		return q.Id, types.ChatInputAnswerValue{Value: &types.ChatInputSelectedManyAnswerValue{Kind: types.ChatInputAnswerValueKindSelectedMany, Value: chosen, FreeformValues: free}}, true
	}
	return "", types.ChatInputAnswerValue{}, false
}
