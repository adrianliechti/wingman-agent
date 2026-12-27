package pi

import (
	"context"
	"encoding/json"
	"errors"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/adrianliechti/wingman-agent/pkg/acp"
)

type extensionUI struct {
	ID          string             `json:"id"`
	Method      string             `json:"method"`
	Title       string             `json:"title"`
	Message     string             `json:"message"`
	NotifyType  acp.NoticeSeverity `json:"notifyType"`
	Options     []string           `json:"options"`
	Placeholder *string            `json:"placeholder"`
	Prefill     *string            `json:"prefill"`
	Timeout     int64              `json:"timeout"`
}

func (t *turn) handleExtensionUI(raw json.RawMessage) {
	var p extensionUI
	if json.Unmarshal(raw, &p) != nil || p.ID == "" {
		return
	}
	switch p.Method {
	case "notify":
		if p.NotifyType != acp.NoticeSeverityError && p.NotifyType != acp.NoticeSeverityWarning {
			p.NotifyType = acp.NoticeSeverityInfo
		}
		if p.Message != "" {
			t.emit(acp.UpdateNotice(p.NotifyType, p.Message, ""))
		}
	case "input", "editor", "confirm", "select":
		ctx := t.ctx
		if p.Timeout > 0 && p.Timeout <= (1<<63-1)/int64(time.Millisecond) {
			var cancel context.CancelFunc
			ctx, cancel = context.WithTimeout(ctx, time.Duration(p.Timeout)*time.Millisecond)
			defer cancel()
		}
		reply := t.dialog(ctx, p)
		if reply == nil {
			reply = map[string]any{"cancelled": true}
		}
		reply["id"] = p.ID
		t.sess.proc.sendExtensionResponse(reply)
	}
	// Other extension UI methods are fire-and-forget.
}

// Pi's text dialogs have no out-of-band channel for entering credentials.
// Do not expose credential prompts as ordinary ACP forms.
var credentialDialog = regexp.MustCompile(`(?i)password|passphrase|secret|credential|api[ _-]?key|private[ _-]?key|token|one[ -]?time (?:code|password)|verification code|recovery code|authorization code`)

func (t *turn) dialog(ctx context.Context, p extensionUI) map[string]any {
	if p.Title == "" {
		p.Title = "Pi " + p.Method
	}
	if p.Method == "select" && len(p.Options) == 0 {
		return nil
	}
	if p.Method == "input" || p.Method == "editor" {
		if !t.sess.formElicitation || credentialDialog.MatchString(p.Title) || credentialDialog.MatchString(p.Message) ||
			(p.Placeholder != nil && credentialDialog.MatchString(*p.Placeholder)) {
			return nil
		}
	}
	if t.sess.formElicitation {
		answer, err := t.askForm(ctx, p)
		var rpc *acp.RequestError
		if !errors.As(err, &rpc) || rpc.Code != acp.CodeMethodNotFound {
			return answer
		}
		// The client advertised forms but does not implement them. Fall
		// back only in this case. Never ask twice after a refusal.
	}
	if p.Method != "select" && p.Method != "confirm" {
		return nil
	}
	req := acp.RequestPermissionRequest{SessionId: t.sess.id, Title: p.Title}
	if p.Message != "" {
		req.Description = &p.Message
	}
	if p.Method == "confirm" {
		req.Options = []acp.PermissionOption{
			{OptionId: "yes", Name: "Yes", Kind: acp.PermissionOptionKindAllowOnce},
			{OptionId: "no", Name: "No", Kind: acp.PermissionOptionKindRejectOnce},
		}
	} else {
		for i, choice := range p.Options {
			req.Options = append(req.Options, acp.PermissionOption{
				OptionId: acp.PermissionOptionId("choice-" + strconv.Itoa(i)), Name: choice, Kind: acp.PermissionOptionKindAllowOnce,
			})
		}
	}
	result, err := acp.Call(ctx, func() (acp.RequestPermissionResponse, error) {
		return t.conn.RequestPermission(ctx, req)
	})
	if err == nil && result.Outcome.Selected != nil {
		for _, option := range req.Options {
			if option.OptionId == result.Outcome.Selected.OptionId {
				if p.Method == "confirm" {
					return map[string]any{"confirmed": option.OptionId == "yes"}
				}
				return map[string]any{"value": option.Name}
			}
		}
	}
	return nil
}

func (t *turn) askForm(ctx context.Context, p extensionUI) (map[string]any, error) {
	var field acp.ElicitationPropertySchema
	var required []string
	switch p.Method {
	case "confirm":
		field.Boolean = &acp.ElicitationPropertySchemaBoolean{Title: new("Confirm"), Default: new(false)}
		required = []string{"value"}
	case "select":
		field.String = &acp.ElicitationPropertySchemaString{Title: new("Choice")}
		for _, option := range p.Options {
			if !slices.Contains(field.String.Enum, option) {
				field.String.Enum = append(field.String.Enum, option)
			}
		}
		required = []string{"value"}
	default:
		field.String = &acp.ElicitationPropertySchemaString{Title: new("Answer"), Description: p.Placeholder, Default: p.Prefill}
	}
	form := &acp.CreateElicitationForm{
		Session: &acp.ElicitationSessionScope{SessionId: t.sess.id},
		Message: strings.TrimSpace(p.Title + "\n\n" + p.Message),
		RequestedSchema: acp.ElicitationSchema{
			Properties: map[string]acp.ElicitationPropertySchema{"value": field},
			Required:   required,
		},
	}
	reply, err := acp.Call(ctx, func() (acp.CreateElicitationResponse, error) {
		return t.conn.CreateElicitation(ctx, acp.CreateElicitationRequest{Form: form})
	})
	if err != nil || reply.Accept == nil {
		return nil, err
	}
	value, present := reply.Accept.Content["value"]
	if p.Method == "confirm" {
		return map[string]any{"confirmed": value.Boolean != nil && bool(*value.Boolean)}, nil
	}
	if !present && p.Method != "select" {
		return map[string]any{"value": ""}, nil
	}
	if value.String == nil || p.Method == "select" && !slices.Contains(p.Options, string(*value.String)) {
		return nil, nil
	}
	return map[string]any{"value": string(*value.String)}, nil
}
