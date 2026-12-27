package pi

import (
	"context"
	"encoding/json"
	"reflect"
	"testing"

	"github.com/adrianliechti/wingman-agent/pkg/acp"
	"github.com/adrianliechti/wingman-agent/pkg/acp/internal/acptest"
)

type dialogClient struct {
	recordingClient
	form   *acp.CreateElicitationForm
	result acp.CreateElicitationResponse
	err    error
}

func (*dialogClient) Done() <-chan struct{} { return nil }

func (c *dialogClient) CreateElicitation(_ context.Context, p acp.CreateElicitationRequest) (acp.CreateElicitationResponse, error) {
	c.form = p.Form
	return c.result, c.err
}

func TestExtensionDialogs(t *testing.T) {
	accepted := func(value acp.ElicitationContentValue) acp.CreateElicitationResponse {
		return acp.CreateElicitationResponse{Accept: &acp.CreateElicitationAccept{Content: map[string]acp.ElicitationContentValue{"value": value}}}
	}
	cancelled := map[string]any{"cancelled": true}
	for _, test := range []struct {
		name   string
		event  extensionUI
		answer acp.CreateElicitationResponse
		err    error
		form   bool
		want   map[string]any
	}{
		{"text", extensionUI{Method: "input", Title: "Project", Placeholder: new("Project name")}, accepted(acp.NewElicitationContentValueString("a")), nil, true, map[string]any{"value": "a"}},
		{"editor", extensionUI{Method: "editor", Prefill: new("draft")}, acp.CreateElicitationResponse{Accept: &acp.CreateElicitationAccept{}}, nil, true, map[string]any{"value": ""}},
		{"confirmation", extensionUI{Method: "confirm", Message: "Proceed?"}, accepted(acp.NewElicitationContentValueBoolean(false)), nil, true, map[string]any{"confirmed": false}},
		{"choice", extensionUI{Method: "select", Options: []string{"a", "b"}}, accepted(acp.NewElicitationContentValueString("b")), nil, true, map[string]any{"value": "b"}},
		{"invalid answer", extensionUI{Method: "select", Options: []string{"a"}}, accepted(acp.NewElicitationContentValueString("b")), nil, true, cancelled},
		{"declined", extensionUI{Method: "confirm"}, acp.CreateElicitationResponse{Decline: &acp.CreateElicitationDecline{}}, nil, true, cancelled},
		{"missing method", extensionUI{Method: "select", Options: []string{"fallback"}}, acp.CreateElicitationResponse{}, acp.NewMethodNotFound(acp.MethodElicitationCreate), true, map[string]any{"value": "fallback"}},
		{"credential", extensionUI{Method: "input", Title: "Enter API key"}, acp.CreateElicitationResponse{}, nil, false, cancelled},
		{"empty choices", extensionUI{Method: "select"}, acp.CreateElicitationResponse{}, nil, false, cancelled},
	} {
		t.Run(test.name, func(t *testing.T) {
			writer := &bufferWriteCloser{}
			client := &dialogClient{result: test.answer, err: test.err}
			turn := &turn{ctx: t.Context(), conn: client, sess: &session{id: "s", formElicitation: true, proc: &process{stdin: writer, done: make(chan struct{})}}}
			test.event.ID = "ui"
			data, _ := json.Marshal(test.event)
			turn.handleExtensionUI(data)
			if (client.form != nil) != test.form {
				t.Fatalf("form = %+v", client.form)
			}
			if client.form != nil {
				data, err := json.Marshal(acp.CreateElicitationRequest{Form: client.form})
				var wire any
				if err != nil || json.Unmarshal(data, &wire) != nil {
					t.Fatalf("encode form: %s, %v", data, err)
				}
				acptest.ValidateV2Strict(t, "CreateElicitationRequest", wire)
				if client.form.Session.SessionId != "s" {
					t.Fatal("form has wrong scope")
				}
				if field := client.form.RequestedSchema.Properties["value"].String; field != nil && (!reflect.DeepEqual(field.Default, test.event.Prefill) || !reflect.DeepEqual(field.Description, test.event.Placeholder)) {
					t.Fatalf("text schema = %+v", field)
				}
			}
			var got map[string]any
			if err := json.Unmarshal(writer.Bytes(), &got); err != nil {
				t.Fatal(err)
			}
			if got["id"] != "ui" || got["type"] != "extension_ui_response" {
				t.Fatalf("response = %v", got)
			}
			delete(got, "id")
			delete(got, "type")
			if !reflect.DeepEqual(got, test.want) {
				t.Fatalf("got %v, want %v", got, test.want)
			}
		})
	}
}

func TestExtensionNotificationIsNotChatOutput(t *testing.T) {
	client := &dialogClient{}
	turn := &turn{ctx: t.Context(), conn: client, sess: &session{id: "s"}}
	turn.handleExtensionUI(json.RawMessage(`{"method":"notify","id":"note","message":"Unavailable","notifyType":"warning"}`))
	if u := client.last(); u.Notice == nil || u.Notice.Severity != acp.NoticeSeverityWarning || u.Notice.Title != "Unavailable" {
		t.Fatalf("update = %+v", u)
	}
}
