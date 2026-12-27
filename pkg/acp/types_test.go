package acp_test

import (
	"bytes"
	"encoding/json"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/adrianliechti/wingman-agent/pkg/acp"
	"github.com/adrianliechti/wingman-agent/pkg/acp/internal/acptest"
)

// wireForm checks how a value travels. It encodes to want; want is valid for
// the named definition of the protocol schema and holds no member that the
// definition does not declare; and what decodes from want encodes to it
// again. It returns the decoded value.
func wireForm[T any](t *testing.T, definition string, value T, want string) T {
	t.Helper()
	data, err := json.Marshal(value)
	if err != nil {
		t.Fatalf("%s: %v", definition, err)
	}
	if !sameJSON(t, data, []byte(want)) {
		t.Fatalf("%s encodes to\n%s\nwant\n%s", definition, data, want)
	}
	var plain any
	if err := json.Unmarshal(data, &plain); err != nil {
		t.Fatal(err)
	}
	acptest.ValidateV2Strict(t, definition, plain)
	var back T
	if err := json.Unmarshal([]byte(want), &back); err != nil {
		t.Fatalf("%s: decoding %s: %v", definition, want, err)
	}
	again, err := json.Marshal(back)
	if err != nil || !bytes.Equal(again, data) {
		t.Fatalf("%s decodes to a value that encodes to\n%s\nwant\n%s (%v)", definition, again, data, err)
	}
	// A variant written from one of the union's own fields is one the
	// package knows, so it has to come back in such a field too.
	if written, read := unknownVariant(value), unknownVariant(back); written != read {
		t.Fatalf("%s: %s is read as an unknown variant: %v, written as one: %v", definition, want, read, written)
	}
	return back
}

// unknownVariant reports whether a union value holds a variant in its Other
// field.
func unknownVariant(v any) bool {
	value := reflect.Indirect(reflect.ValueOf(v))
	if value.Kind() != reflect.Struct {
		return false
	}
	other := value.FieldByName("Other")
	return other.IsValid() && other.Len() > 0
}

// sameJSON compares two documents by what they say, with numbers digit by
// digit.
func sameJSON(t *testing.T, a, b []byte) bool {
	t.Helper()
	decode := func(data []byte) any {
		decoder := json.NewDecoder(bytes.NewReader(data))
		decoder.UseNumber()
		var v any
		if err := decoder.Decode(&v); err != nil {
			t.Fatalf("%s: %v", data, err)
		}
		return v
	}
	return reflect.DeepEqual(decode(a), decode(b))
}

// refused fails the test when one of the documents decodes into a T.
func refused[T any](t *testing.T, documents ...string) {
	t.Helper()
	for _, document := range documents {
		var v T
		if err := json.Unmarshal([]byte(document), &v); err == nil {
			t.Fatalf("%s decoded into %+v", document, v)
		}
	}
}

// unencodable fails the test when a value encodes.
func unencodable(t *testing.T, values ...any) {
	t.Helper()
	for _, value := range values {
		if data, err := json.Marshal(value); err == nil {
			t.Fatalf("%T encoded to %s", value, data)
		}
	}
}

var wireMeta = acp.Meta{"example.org/origin": "test"}

const (
	wireMetaJSON        = `"_meta":{"example.org/origin":"test"}`
	wireAnnotationsJSON = `"annotations":{"audience":["user","assistant"],"lastModified":"2026-01-02T03:04:05Z","priority":0.5}`
)

func wireAnnotations() *acp.Annotations {
	return &acp.Annotations{Audience: []acp.Role{acp.RoleUser, acp.RoleAssistant}, LastModified: new("2026-01-02T03:04:05Z"), Priority: new(0.5)}
}

func TestContentBlocksOnTheWire(t *testing.T) {
	const extras = wireAnnotationsJSON + "," + wireMetaJSON

	text := wireForm(t, "ContentBlock", acp.ContentBlock{Text: &acp.ContentBlockText{Text: "hi", Annotations: wireAnnotations(), Meta: wireMeta}},
		`{"type":"text","text":"hi",`+extras+`}`)
	if text.Text.Text != "hi" || *text.Text.Annotations.Priority != 0.5 || !slices.Equal(text.Text.Annotations.Audience, []acp.Role{"user", "assistant"}) || text.Text.Meta["example.org/origin"] != "test" {
		t.Fatalf("text = %+v", text.Text)
	}
	wireForm(t, "ContentBlock", acp.TextBlock("plain"), `{"type":"text","text":"plain"}`)
	// A text without characters is still a text.
	wireForm(t, "ContentBlock", acp.TextBlock(""), `{"type":"text","text":""}`)

	wireForm(t, "ContentBlock", acp.ContentBlock{Image: &acp.ContentBlockImage{Data: "aGk=", MimeType: "image/png", Uri: new("https://example.org/a.png"), Annotations: wireAnnotations(), Meta: wireMeta}},
		`{"type":"image","data":"aGk=","mimeType":"image/png","uri":"https://example.org/a.png",`+extras+`}`)
	wireForm(t, "ContentBlock", acp.ImageBlock("aGk=", "image/png"), `{"type":"image","data":"aGk=","mimeType":"image/png"}`)

	wireForm(t, "ContentBlock", acp.ContentBlock{Audio: &acp.ContentBlockAudio{Data: "aGk=", MimeType: "audio/wav", Annotations: wireAnnotations(), Meta: wireMeta}},
		`{"type":"audio","data":"aGk=","mimeType":"audio/wav",`+extras+`}`)
	wireForm(t, "ContentBlock", acp.AudioBlock("aGk=", "audio/wav"), `{"type":"audio","data":"aGk=","mimeType":"audio/wav"}`)

	link := wireForm(t, "ContentBlock", acp.ContentBlock{ResourceLink: &acp.ContentBlockResourceLink{
		Name: "a.go", Uri: "file:///work/a.go", Title: new("A"), Description: new("Source"),
		Icons:    []acp.Icon{{Src: "https://example.org/i.png", MimeType: new("image/png"), Sizes: []string{"16x16", "32x32"}, Theme: new("dark"), Meta: wireMeta}},
		MimeType: new("text/x-go"), Size: new(int64(42)), Annotations: wireAnnotations(), Meta: wireMeta,
	}}, `{"type":"resource_link","name":"a.go","uri":"file:///work/a.go","title":"A","description":"Source",
		"icons":[{"src":"https://example.org/i.png","mimeType":"image/png","sizes":["16x16","32x32"],"theme":"dark",`+wireMetaJSON+`}],
		"mimeType":"text/x-go","size":42,`+extras+`}`)
	if *link.ResourceLink.Size != 42 || *link.ResourceLink.Icons[0].Theme != "dark" {
		t.Fatalf("resource link = %+v", link.ResourceLink)
	}
	wireForm(t, "ContentBlock", acp.ResourceLinkBlock("a.go", "file:///work/a.go"), `{"type":"resource_link","name":"a.go","uri":"file:///work/a.go"}`)

	embedded := wireForm(t, "ContentBlock", acp.ContentBlock{Resource: &acp.ContentBlockResource{
		Resource:    acp.EmbeddedResourceResource{TextResourceContents: &acp.TextResourceContents{Text: "package a", Uri: "file:///work/a.go", MimeType: new("text/x-go"), Meta: wireMeta}},
		Annotations: wireAnnotations(), Meta: wireMeta,
	}}, `{"type":"resource","resource":{"text":"package a","uri":"file:///work/a.go","mimeType":"text/x-go",`+wireMetaJSON+`},`+extras+`}`)
	if contents := embedded.Resource.Resource; contents.TextResourceContents == nil || contents.BlobResourceContents != nil || contents.TextResourceContents.Text != "package a" {
		t.Fatalf("embedded text = %+v", contents)
	}
	embedded = wireForm(t, "ContentBlock", acp.ResourceBlock(acp.EmbeddedResourceResource{BlobResourceContents: &acp.BlobResourceContents{Blob: "aGk=", Uri: "file:///work/a.bin", MimeType: new("application/octet-stream"), Meta: wireMeta}}),
		`{"type":"resource","resource":{"blob":"aGk=","uri":"file:///work/a.bin","mimeType":"application/octet-stream",`+wireMetaJSON+`}}`)
	if contents := embedded.Resource.Resource; contents.BlobResourceContents == nil || contents.TextResourceContents != nil || contents.BlobResourceContents.Blob != "aGk=" {
		t.Fatalf("embedded blob = %+v", contents)
	}

	// A block of a type this package does not model passes through as it came.
	const skill = `{"type":"skill","name":"review",` + wireMetaJSON + `}`
	other := wireForm(t, "ContentBlock", acp.ContentBlock{Other: json.RawMessage(skill)}, skill)
	if other.Text != nil || string(other.Other) != skill {
		t.Fatalf("unknown block = %+v", other)
	}

	unencodable(t, acp.ContentBlock{}, acp.ContentBlock{Resource: &acp.ContentBlockResource{}}, acp.EmbeddedResourceResource{})
	refused[acp.ContentBlock](t, `"text"`, `[]`, `{"type":7}`, `{"type":"text","text":7}`, `{"type":"image","data":{}}`)
}

func TestEmbeddedResourceIsTextOrBlob(t *testing.T) {
	var resource acp.EmbeddedResourceResource
	if err := json.Unmarshal([]byte(`{"uri":"file:///a","text":""}`), &resource); err != nil || resource.TextResourceContents == nil || resource.BlobResourceContents != nil {
		t.Fatalf("empty text = %+v, %v", resource, err)
	}
	if err := json.Unmarshal([]byte(`{"uri":"file:///a","blob":"aGk="}`), &resource); err != nil || resource.BlobResourceContents == nil || resource.TextResourceContents != nil {
		t.Fatalf("blob = %+v, %v", resource, err)
	}
	// With both, the text is the content.
	if err := json.Unmarshal([]byte(`{"uri":"file:///a","blob":"aGk=","text":"t","mimeType":"text/plain"}`), &resource); err != nil || resource.BlobResourceContents != nil || resource.TextResourceContents == nil || resource.TextResourceContents.Text != "t" || *resource.TextResourceContents.MimeType != "text/plain" {
		t.Fatalf("text and blob = %+v, %v", resource, err)
	}

	// A resource without content is not a resource, wherever it stands.
	for _, document := range []string{`{}`, `{"uri":"file:///a"}`, `{"uri":"file:///a","mimeType":"text/plain"}`} {
		err := json.Unmarshal([]byte(document), &resource)
		if err == nil || !strings.Contains(err.Error(), "neither text nor blob") {
			t.Fatalf("%s decoded: %+v, %v", document, resource, err)
		}
	}
	refused[acp.ContentBlock](t, `{"type":"resource","resource":{"uri":"file:///a"}}`)
	refused[acp.PromptRequest](t, `{"sessionId":"s","prompt":[{"type":"text","text":"read"},{"type":"resource","resource":{"uri":"file:///a"}}]}`)
	refused[acp.SessionNotification](t, `{"sessionId":"s","update":{"sessionUpdate":"agent_message_chunk","messageId":"m","content":{"type":"resource","resource":{"uri":"file:///a"}}}}`)
}

// updateForm is wireForm for a session update, alone and in its
// notification.
func updateForm(t *testing.T, update acp.SessionUpdate, want string) acp.SessionUpdate {
	t.Helper()
	back := wireForm(t, "SessionUpdate", update, want)
	var tag struct {
		SessionUpdate string `json:"sessionUpdate"`
	}
	if err := json.Unmarshal([]byte(want), &tag); err != nil || tag.SessionUpdate == "" || update.Kind() != tag.SessionUpdate || back.Kind() != tag.SessionUpdate {
		t.Fatalf("kind of %s: %q written, %q read (%v)", want, update.Kind(), back.Kind(), err)
	}
	wireForm(t, "UpdateSessionNotification", acp.SessionNotification{SessionId: "s1", Update: update, Meta: wireMeta},
		`{"sessionId":"s1","update":`+want+`,`+wireMetaJSON+`}`)
	return back
}

func TestMessageUpdatesOnTheWire(t *testing.T) {
	// A chunk appends to a message.
	chunk := func() *acp.ContentChunk {
		return &acp.ContentChunk{MessageId: "m1", Content: acp.TextBlock("hi"), Meta: wireMeta}
	}
	const chunkJSON = `"messageId":"m1","content":{"type":"text","text":"hi"},` + wireMetaJSON
	user := updateForm(t, acp.SessionUpdate{UserMessageChunk: chunk()}, `{"sessionUpdate":"user_message_chunk",`+chunkJSON+`}`)
	if user.UserMessageChunk.MessageId != "m1" || user.UserMessageChunk.Content.Text.Text != "hi" {
		t.Fatalf("chunk = %+v", user.UserMessageChunk)
	}
	updateForm(t, acp.SessionUpdate{AgentMessageChunk: chunk()}, `{"sessionUpdate":"agent_message_chunk",`+chunkJSON+`}`)
	updateForm(t, acp.SessionUpdate{AgentThoughtChunk: chunk()}, `{"sessionUpdate":"agent_thought_chunk",`+chunkJSON+`}`)

	// A message creates one or replaces its content. Each member is left
	// out, null or a value.
	message := func() *acp.Message {
		return &acp.Message{MessageId: "m1", Content: acp.PatchSet([]acp.ContentBlock{acp.TextBlock("hi"), acp.ImageBlock("aGk=", "image/png")}), Meta: acp.PatchSet(wireMeta)}
	}
	const messageJSON = `"messageId":"m1","content":[{"type":"text","text":"hi"},{"type":"image","data":"aGk=","mimeType":"image/png"}],` + wireMetaJSON
	whole := updateForm(t, acp.SessionUpdate{UserMessage: message()}, `{"sessionUpdate":"user_message",`+messageJSON+`}`)
	if content, ok := whole.UserMessage.Content.Value(); !ok || len(content) != 2 || content[1].Image == nil {
		t.Fatalf("message = %+v", whole.UserMessage)
	}
	updateForm(t, acp.SessionUpdate{AgentMessage: message()}, `{"sessionUpdate":"agent_message",`+messageJSON+`}`)
	updateForm(t, acp.SessionUpdate{AgentThought: message()}, `{"sessionUpdate":"agent_thought",`+messageJSON+`}`)

	bare := updateForm(t, acp.SessionUpdate{AgentMessage: &acp.Message{MessageId: "m2"}}, `{"sessionUpdate":"agent_message","messageId":"m2"}`)
	if !bare.AgentMessage.Content.IsUnset() || !bare.AgentMessage.Meta.IsUnset() {
		t.Fatalf("message without content = %+v", bare.AgentMessage)
	}
	cleared := updateForm(t, acp.SessionUpdate{AgentThought: &acp.Message{MessageId: "m3", Content: acp.PatchNull[[]acp.ContentBlock](), Meta: acp.PatchNull[acp.Meta]()}},
		`{"sessionUpdate":"agent_thought","messageId":"m3","content":null,"_meta":null}`)
	if !cleared.AgentThought.Content.IsNull() || !cleared.AgentThought.Meta.IsNull() {
		t.Fatalf("cleared message = %+v", cleared.AgentThought)
	}
	// Content without blocks is a value too: the message is empty.
	empty := updateForm(t, acp.SessionUpdate{UserMessage: &acp.Message{MessageId: "m4", Content: acp.PatchSet([]acp.ContentBlock(nil))}},
		`{"sessionUpdate":"user_message","messageId":"m4","content":[]}`)
	if content, ok := empty.UserMessage.Content.Value(); !ok || len(content) != 0 {
		t.Fatalf("empty message = %+v", empty.UserMessage)
	}

	// The helpers leave the message to the connection.
	for kind, update := range map[string]acp.SessionUpdate{
		"user_message_chunk":  acp.UpdateUserMessageText("hi"),
		"agent_message_chunk": acp.UpdateAgentMessageText("hi"),
		"agent_thought_chunk": acp.UpdateAgentThoughtText("hi"),
	} {
		updateForm(t, update, `{"sessionUpdate":"`+kind+`","messageId":"","content":{"type":"text","text":"hi"}}`)
	}
	if image := acp.UpdateUserMessage(acp.ImageBlock("aGk=", "image/png")); image.UserMessageChunk.Content.Image == nil || acp.UpdateAgentMessage(acp.TextBlock("a")).AgentMessageChunk == nil || acp.UpdateAgentThought(acp.TextBlock("a")).AgentThoughtChunk == nil {
		t.Fatal("a message helper built another update")
	}
}

func TestStateUpdatesOnTheWire(t *testing.T) {
	running := updateForm(t, acp.SessionUpdate{StateUpdate: &acp.StateUpdate{State: acp.SessionStateRunning, Background: []acp.BackgroundWork{
		{Type: "terminal", TerminalId: new(acp.TerminalId("term-1"))},
		{Type: "tool_call", ToolCallId: new(acp.ToolCallId("call-1")), Meta: wireMeta},
		{Type: "subagent", SessionId: new(acp.SessionId("child"))},
	}, Meta: wireMeta}}, `{"sessionUpdate":"state_update","state":"running","background":[
		{"type":"terminal","terminalId":"term-1"},{"type":"tool_call","toolCallId":"call-1",`+wireMetaJSON+`},{"type":"subagent","sessionId":"child"}],`+wireMetaJSON+`}`)
	if work := running.StateUpdate.Background; len(work) != 3 || *work[0].TerminalId != "term-1" || *work[1].ToolCallId != "call-1" || *work[2].SessionId != "child" {
		t.Fatalf("background = %+v", work)
	}
	updateForm(t, acp.SessionUpdate{StateUpdate: &acp.StateUpdate{State: acp.SessionStateRequiresAction}}, `{"sessionUpdate":"state_update","state":"requires_action"}`)
	updateForm(t, acp.SessionUpdate{StateUpdate: &acp.StateUpdate{State: acp.SessionStateUnknown}}, `{"sessionUpdate":"state_update","state":"unknown"}`)
	// An idle session that just was resumed ended no turn.
	updateForm(t, acp.SessionUpdate{StateUpdate: &acp.StateUpdate{State: acp.SessionStateIdle}}, `{"sessionUpdate":"state_update","state":"idle"}`)

	for _, reason := range []acp.StopReason{acp.StopReasonEndTurn, acp.StopReasonMaxTokens, acp.StopReasonMaxTurnRequests, acp.StopReasonRefusal, acp.StopReasonCancelled, "_example.org/budget"} {
		idle := updateForm(t, acp.SessionUpdate{StateUpdate: &acp.StateUpdate{State: acp.SessionStateIdle, StopReason: &reason}},
			`{"sessionUpdate":"state_update","state":"idle","stopReason":"`+string(reason)+`"}`)
		if *idle.StateUpdate.StopReason != reason {
			t.Fatalf("stop reason = %q, want %q", *idle.StateUpdate.StopReason, reason)
		}
	}
	usage := updateForm(t, acp.SessionUpdate{TokenUsage: &acp.TokenUsage{Model: new("model-a"), Usage: acp.TokenCounts{
		TotalTokens: 12, InputTokens: new(int64(5)), OutputTokens: new(int64(7)), ThoughtTokens: new(int64(3)), CachedReadTokens: new(int64(2)), CachedWriteTokens: new(int64(0)), Meta: wireMeta,
	}}}, `{"sessionUpdate":"token_usage","model":"model-a",
		"usage":{"totalTokens":12,"inputTokens":5,"outputTokens":7,"thoughtTokens":3,"cachedReadTokens":2,"cachedWriteTokens":0,`+wireMetaJSON+`}}`)
	if got := usage.TokenUsage.Usage; got.TotalTokens != 12 || *got.ThoughtTokens != 3 || *got.CachedWriteTokens != 0 {
		t.Fatalf("usage = %+v", got)
	}
	updateForm(t, acp.SessionUpdate{TokenUsage: &acp.TokenUsage{}},
		`{"sessionUpdate":"token_usage","usage":{"totalTokens":0}}`)
	updateForm(t, acp.SessionUpdate{UsageUpdate: &acp.UsageUpdate{CumulativeUsage: acp.PatchSet(acp.CumulativeUsage{
		TokenCounts: acp.TokenCounts{TotalTokens: 12}, Models: []acp.ModelUsage{{Model: "model-a", Usage: acp.TokenCounts{TotalTokens: 12}}},
	})}}, `{"sessionUpdate":"usage_update","cumulativeUsage":{"totalTokens":12,"models":[{"model":"model-a","usage":{"totalTokens":12}}]}}`)
	updateForm(t, acp.SessionUpdate{UsageUpdate: &acp.UsageUpdate{CumulativeUsage: acp.PatchNull[acp.CumulativeUsage]()}},
		`{"sessionUpdate":"usage_update","cumulativeUsage":null}`)

	// A failed turn carries the error beside its stop reason.
	failed := updateForm(t, acp.SessionUpdate{StateUpdate: &acp.StateUpdate{State: acp.SessionStateIdle, StopReason: new(acp.StopReasonError),
		Error: &acp.RequestError{Code: acp.CodeInternalError, Message: "Internal error", Data: json.RawMessage(`{"request":9007199254740993}`)}}},
		`{"sessionUpdate":"state_update","state":"idle","stopReason":"error","error":{"code":-32603,"message":"Internal error","data":{"request":9007199254740993}}}`)
	if got := failed.StateUpdate.Error; got.Code != acp.CodeInternalError || got.Message != "Internal error" || string(got.Data) != `{"request":9007199254740993}` {
		t.Fatalf("error = %+v", got)
	}
	updateForm(t, acp.SessionUpdate{StateUpdate: &acp.StateUpdate{State: acp.SessionStateIdle, StopReason: new(acp.StopReasonError)}},
		`{"sessionUpdate":"state_update","state":"idle","stopReason":"error"}`)
}

func TestToolCallUpdatesOnTheWire(t *testing.T) {
	content := []acp.ToolCallContent{acp.ToolContent(acp.TextBlock("writing"))}
	locations := []acp.ToolCallLocation{{Path: "/work/a.txt", Line: new(int64(3)), Meta: wireMeta}, {Path: "/work/b.txt"}}
	const (
		contentJSON   = `"content":[{"type":"content","content":{"type":"text","text":"writing"}}]`
		locationsJSON = `"locations":[{"path":"/work/a.txt","line":3,` + wireMetaJSON + `},{"path":"/work/b.txt"}]`
		rawInput      = `{"path":"a.txt","size":9007199254740993}`
	)

	// An update names the members it changes.
	changed := updateForm(t, acp.SessionUpdate{ToolCallUpdate: &acp.ToolCallUpdate{
		ToolCallId: "call-1", Name: acp.PatchSet("write_file"), Title: acp.PatchSet("Write a.txt"), Kind: acp.PatchSet(acp.ToolKindEdit),
		Status: acp.PatchSet(acp.ToolCallStatusInProgress), Content: acp.PatchSet(content), Locations: acp.PatchSet(locations),
		RawInput: acp.PatchSet(json.RawMessage(rawInput)), RawOutput: acp.PatchSet(json.RawMessage(`"ok"`)),
		Capabilities: acp.PatchSet(acp.ToolCallCapabilities{Cancel: &struct{}{}}), Meta: acp.PatchSet(wireMeta),
	}}, `{"sessionUpdate":"tool_call_update","toolCallId":"call-1","name":"write_file","title":"Write a.txt","kind":"edit","status":"in_progress",`+
		contentJSON+`,`+locationsJSON+`,"rawInput":`+rawInput+`,"rawOutput":"ok","capabilities":{"cancel":{}},`+wireMetaJSON+`}`)
	call := changed.ToolCallUpdate
	if title, _ := call.Title.Value(); title != "Write a.txt" || *call.Kind.Ptr() != acp.ToolKindEdit || *call.Status.Ptr() != acp.ToolCallStatusInProgress {
		t.Fatalf("tool call = %+v", call)
	}
	if input, _ := call.RawInput.Value(); string(input) != rawInput {
		t.Fatalf("raw input = %s", input)
	}
	if capabilities, ok := call.Capabilities.Value(); !ok || capabilities.Cancel == nil {
		t.Fatalf("capabilities = %+v", call.Capabilities)
	}
	if places, _ := call.Locations.Value(); len(places) != 2 || *places[0].Line != 3 || places[1].Line != nil {
		t.Fatalf("locations = %+v", places)
	}

	untouched := updateForm(t, acp.SessionUpdate{ToolCallUpdate: &acp.ToolCallUpdate{ToolCallId: "call-1"}}, `{"sessionUpdate":"tool_call_update","toolCallId":"call-1"}`)
	if call := untouched.ToolCallUpdate; !call.Title.IsUnset() || !call.Content.IsUnset() || !call.RawInput.IsUnset() || !call.Capabilities.IsUnset() || !call.Meta.IsUnset() {
		t.Fatalf("update that names nothing = %+v", call)
	}
	reset := updateForm(t, acp.SessionUpdate{ToolCallUpdate: &acp.ToolCallUpdate{
		ToolCallId: "call-1", Name: acp.PatchNull[string](), Title: acp.PatchNull[string](), Kind: acp.PatchNull[acp.ToolKind](),
		Status: acp.PatchNull[acp.ToolCallStatus](), Content: acp.PatchNull[[]acp.ToolCallContent](), Locations: acp.PatchNull[[]acp.ToolCallLocation](),
		RawInput: acp.PatchNull[json.RawMessage](), RawOutput: acp.PatchNull[json.RawMessage](),
		Capabilities: acp.PatchNull[acp.ToolCallCapabilities](), Meta: acp.PatchNull[acp.Meta](),
	}}, `{"sessionUpdate":"tool_call_update","toolCallId":"call-1","name":null,"title":null,"kind":null,"status":null,"content":null,"locations":null,
		"rawInput":null,"rawOutput":null,"capabilities":null,"_meta":null}`)
	if call := reset.ToolCallUpdate; !call.Name.IsNull() || !call.Status.IsNull() || !call.Content.IsNull() || !call.RawInput.IsNull() || !call.RawOutput.IsNull() || !call.Capabilities.IsNull() || !call.Meta.IsNull() {
		t.Fatalf("update that clears everything = %+v", call)
	}
	for _, status := range []acp.ToolCallStatus{acp.ToolCallStatusPending, acp.ToolCallStatusInProgress, acp.ToolCallStatusPaused, acp.ToolCallStatusCompleted, acp.ToolCallStatusFailed, acp.ToolCallStatusCancelled} {
		updateForm(t, acp.UpdateToolCall("call-1", acp.WithUpdateStatus(status)), `{"sessionUpdate":"tool_call_update","toolCallId":"call-1","status":"`+string(status)+`"}`)
	}
	for _, kind := range []acp.ToolKind{acp.ToolKindRead, acp.ToolKindEdit, acp.ToolKindDelete, acp.ToolKindMove, acp.ToolKindSearch, acp.ToolKindExecute, acp.ToolKindThink, acp.ToolKindFetch, acp.ToolKindSwitchMode, acp.ToolKindOther} {
		updateForm(t, acp.UpdateToolCall("call-1", acp.WithUpdateKind(kind)), `{"sessionUpdate":"tool_call_update","toolCallId":"call-1","kind":"`+string(kind)+`"}`)
	}

	// A whole tool call is an update that sets every member: what it leaves
	// empty is cleared for the client. The client reads it as an update.
	started := acp.StartToolCall("call-1", "Write a.txt", acp.WithStartName("write_file"), acp.WithStartKind(acp.ToolKindEdit), acp.WithStartStatus(acp.ToolCallStatusPending),
		acp.WithStartContent(content), acp.WithStartLocations(locations), acp.WithStartRawInput(json.RawMessage(rawInput)), acp.WithStartRawOutput([]int{1, 2}))
	started.ToolCall.Meta = wireMeta
	snapshot := updateForm(t, started, `{"sessionUpdate":"tool_call_update","toolCallId":"call-1","name":"write_file","title":"Write a.txt","kind":"edit","status":"pending",`+
		contentJSON+`,`+locationsJSON+`,"rawInput":`+rawInput+`,"rawOutput":[1,2],`+wireMetaJSON+`}`)
	if snapshot.ToolCall != nil || snapshot.ToolCallUpdate == nil || snapshot.ToolCallUpdate.ToolCallId != "call-1" {
		t.Fatalf("tool call read back = %+v", snapshot)
	}
	minimal := updateForm(t, acp.StartToolCall("call-2", "Think"), `{"sessionUpdate":"tool_call_update","toolCallId":"call-2","name":null,"title":"Think","kind":null,"status":null,
		"content":null,"locations":null,"rawInput":null,"rawOutput":null,"_meta":null}`)
	if call := minimal.ToolCallUpdate; !call.Name.IsNull() || !call.Kind.IsNull() || !call.Content.IsNull() || !call.Meta.IsNull() || !call.Capabilities.IsUnset() {
		t.Fatalf("tool call with a title only = %+v", call)
	}
	if update := (acp.ToolCall{ToolCallId: "call-3", Title: "T", Status: acp.ToolCallStatusFailed}).Update(); update.ToolCallId != "call-3" || *update.Status.Ptr() != acp.ToolCallStatusFailed || !update.RawOutput.IsNull() {
		t.Fatalf("update of a tool call = %+v", update)
	}

	chunk := updateForm(t, acp.SessionUpdate{ToolCallContentChunk: &acp.ToolCallContentChunk{ToolCallId: "call-1", Content: acp.ToolCallContent{Terminal: &acp.ToolCallContentTerminal{TerminalId: "term-1"}}, Meta: wireMeta}},
		`{"sessionUpdate":"tool_call_content_chunk","toolCallId":"call-1","content":{"type":"terminal","terminalId":"term-1"},`+wireMetaJSON+`}`)
	if chunk.ToolCallContentChunk.Content.Terminal.TerminalId != "term-1" {
		t.Fatalf("content chunk = %+v", chunk.ToolCallContentChunk)
	}
}

func TestToolCallOptionsGivenNothingNameNothing(t *testing.T) {
	// An option without a value keeps what the client has.
	kept := acp.UpdateToolCall("call-1", acp.WithUpdateContent(nil), acp.WithUpdateLocations(nil), acp.WithUpdateRawInput(nil), acp.WithUpdateRawOutput(nil))
	if call := kept.ToolCallUpdate; !call.Content.IsUnset() || !call.Locations.IsUnset() || !call.RawInput.IsUnset() || !call.RawOutput.IsUnset() {
		t.Fatalf("update = %+v", call)
	}
	updateForm(t, kept, `{"sessionUpdate":"tool_call_update","toolCallId":"call-1"}`)

	// A list without items is a value: it clears the list.
	emptied := acp.UpdateToolCall("call-1", acp.WithUpdateContent([]acp.ToolCallContent{}), acp.WithUpdateLocations([]acp.ToolCallLocation{}))
	if call := emptied.ToolCallUpdate; call.Content.IsUnset() || call.Content.IsNull() || call.Locations.IsUnset() || call.Locations.IsNull() {
		t.Fatalf("update = %+v", call)
	}
	updateForm(t, emptied, `{"sessionUpdate":"tool_call_update","toolCallId":"call-1","content":[],"locations":[]}`)

	// Input and output are JSON: encoded JSON is kept digit by digit, any
	// other value is encoded.
	updateForm(t, acp.UpdateToolCall("call-1", acp.WithUpdateTitle("Read a.txt"), acp.WithUpdateName("read_file"), acp.WithUpdateKind(acp.ToolKindRead), acp.WithUpdateStatus(acp.ToolCallStatusCompleted),
		acp.WithUpdateContent([]acp.ToolCallContent{acp.ToolContent(acp.TextBlock("done"))}), acp.WithUpdateLocations([]acp.ToolCallLocation{{Path: "/work/a.txt"}}),
		acp.WithUpdateRawInput(map[string]any{"path": "a.txt"}), acp.WithUpdateRawOutput(json.RawMessage(`{"bytes":9007199254740993}`))),
		`{"sessionUpdate":"tool_call_update","toolCallId":"call-1","title":"Read a.txt","name":"read_file","kind":"read","status":"completed",
		"content":[{"type":"content","content":{"type":"text","text":"done"}}],"locations":[{"path":"/work/a.txt"}],"rawInput":{"path":"a.txt"},"rawOutput":{"bytes":9007199254740993}}`)
	updateForm(t, acp.UpdateToolCall("call-1", acp.WithUpdateRawInput([]byte(`[1,2]`)), acp.WithUpdateRawOutput("text")),
		`{"sessionUpdate":"tool_call_update","toolCallId":"call-1","rawInput":[1,2],"rawOutput":"text"}`)

	started := acp.StartToolCall("call-1", "Read", acp.WithStartRawInput(nil), acp.WithStartRawOutput(nil), acp.WithStartContent(nil), acp.WithStartLocations(nil))
	if call := started.ToolCall; call.RawInput != nil || call.RawOutput != nil || call.Content != nil || call.Locations != nil {
		t.Fatalf("tool call = %+v", call)
	}
	started = acp.StartToolCall("call-1", "Read", acp.WithStartRawInput([]byte(`{"path":"a.txt"}`)), acp.WithStartRawOutput(map[string]int{"lines": 3}))
	if call := started.ToolCall; string(call.RawInput) != `{"path":"a.txt"}` || string(call.RawOutput) != `{"lines":3}` {
		t.Fatalf("tool call = %+v", call)
	}
}

func TestToolCallContentOnTheWire(t *testing.T) {
	wrapped := wireForm(t, "ToolCallContent", acp.ToolCallContent{Content: &acp.ToolCallContentContent{Content: acp.TextBlock("done"), Meta: wireMeta}},
		`{"type":"content","content":{"type":"text","text":"done"},`+wireMetaJSON+`}`)
	if wrapped.Content.Content.Text.Text != "done" {
		t.Fatalf("content = %+v", wrapped.Content)
	}
	wireForm(t, "ToolCallContent", acp.ToolContent(acp.ImageBlock("aGk=", "image/png")), `{"type":"content","content":{"type":"image","data":"aGk=","mimeType":"image/png"}}`)

	diff := wireForm(t, "ToolCallContent", acp.ToolCallContent{Diff: &acp.ToolCallContentDiff{Changes: []acp.DiffChange{
		{Operation: acp.DiffOperationAdd, Path: "/work/new.txt", FileType: new(acp.DiffFileTypeText), MimeType: new("text/plain")},
		{Operation: acp.DiffOperationDelete, Path: "/work/old.bin", FileType: new(acp.DiffFileTypeBinary)},
		{Operation: acp.DiffOperationModify, Path: "/work/a.txt"},
		{Operation: acp.DiffOperationMove, Path: "/work/b.txt", OldPath: new("/work/a2.txt"), FileType: new(acp.DiffFileTypeSymlink)},
		{Operation: acp.DiffOperationCopy, Path: "/work/dir2", OldPath: new("/work/dir"), FileType: new(acp.DiffFileTypeDirectory), Meta: wireMeta},
	}, Patch: &acp.DiffPatch{Format: acp.DiffPatchFormatGitPatch, Text: "diff --git a/work/a.txt b/work/a.txt\n", Meta: wireMeta}, Meta: wireMeta}},
		`{"type":"diff","changes":[
			{"operation":"add","path":"/work/new.txt","fileType":"text","mimeType":"text/plain"},
			{"operation":"delete","path":"/work/old.bin","fileType":"binary"},
			{"operation":"modify","path":"/work/a.txt"},
			{"operation":"move","path":"/work/b.txt","oldPath":"/work/a2.txt","fileType":"symlink"},
			{"operation":"copy","path":"/work/dir2","oldPath":"/work/dir","fileType":"directory",`+wireMetaJSON+`}],
		"patch":{"format":"git_patch","text":"diff --git a/work/a.txt b/work/a.txt\n",`+wireMetaJSON+`},`+wireMetaJSON+`}`)
	if changes := diff.Diff.Changes; len(changes) != 5 || changes[3].Operation != acp.DiffOperationMove || *changes[3].OldPath != "/work/a2.txt" || changes[2].OldPath != nil || diff.Diff.Patch.Format != acp.DiffPatchFormatGitPatch {
		t.Fatalf("diff = %+v", diff.Diff)
	}
	wireForm(t, "ToolCallContent", acp.ToolCallContent{Diff: &acp.ToolCallContentDiff{Changes: []acp.DiffChange{{Operation: acp.DiffOperationModify, Path: "/work/a.bin"}}}},
		`{"type":"diff","changes":[{"operation":"modify","path":"/work/a.bin"}]}`)

	wireForm(t, "ToolCallContent", acp.ToolCallContent{Terminal: &acp.ToolCallContentTerminal{TerminalId: "term-1", Meta: wireMeta}}, `{"type":"terminal","terminalId":"term-1",`+wireMetaJSON+`}`)
	wireForm(t, "ToolCallContent", acp.ToolCallContent{Session: &acp.ToolCallContentSession{SessionId: "child", Meta: wireMeta}}, `{"type":"session","sessionId":"child",`+wireMetaJSON+`}`)

	const chart = `{"type":"_example.org/chart","series":[1,2]}`
	if other := wireForm(t, "ToolCallContent", acp.ToolCallContent{Other: json.RawMessage(chart)}, chart); string(other.Other) != chart {
		t.Fatalf("unknown content = %+v", other)
	}
	unencodable(t, acp.ToolCallContent{})
	refused[acp.ToolCallContent](t, `"diff"`, `{"type":1}`, `{"type":"diff","changes":{}}`, `{"type":"content","content":{"type":"resource","resource":{}}}`)
}

// A replacement is written as a diff. The patch is the business of the diff
// tests; here it only has to be one.
func TestFileReplacementsAreWrittenAsDiffs(t *testing.T) {
	encode := func(content acp.ToolCallContent) (*acp.ToolCallContentDiff, string) {
		t.Helper()
		data, err := json.Marshal(content)
		if err != nil {
			t.Fatal(err)
		}
		var plain any
		if err := json.Unmarshal(data, &plain); err != nil {
			t.Fatal(err)
		}
		acptest.ValidateV2Strict(t, "ToolCallContent", plain)
		var back acp.ToolCallContent
		if err := json.Unmarshal(data, &back); err != nil {
			t.Fatal(err)
		}
		if back.Replacement != nil || back.Diff == nil || len(back.Diff.Changes) != 1 || back.Diff.Changes[0].Path != "/work/a.txt" || *back.Diff.Changes[0].FileType != acp.DiffFileTypeText {
			t.Fatalf("%s read back as %+v", data, back)
		}
		if again, err := json.Marshal(back); err != nil || !bytes.Equal(again, data) {
			t.Fatalf("%s read back and written as %s (%v)", data, again, err)
		}
		return back.Diff, string(data)
	}
	patched := func(diff *acp.ToolCallContentDiff, lines ...string) {
		t.Helper()
		if diff.Patch == nil || diff.Patch.Format != acp.DiffPatchFormatGitPatch {
			t.Fatalf("patch = %+v", diff.Patch)
		}
		for _, line := range append([]string{"diff --git ", "--- ", "+++ ", "@@ "}, lines...) {
			if !strings.HasPrefix(diff.Patch.Text, line) && !strings.Contains(diff.Patch.Text, "\n"+line) {
				t.Fatalf("patch has no line that starts with %q:\n%s", line, diff.Patch.Text)
			}
		}
	}

	modified, _ := encode(acp.ToolDiffContent("/work/a.txt", "one\n2\nthree\n", "one\ntwo\nthree\n"))
	if modified.Changes[0].Operation != acp.DiffOperationModify {
		t.Fatalf("changes = %+v", modified.Changes)
	}
	patched(modified, "-two\n", "+2\n", " one\n")

	added, _ := encode(acp.ToolDiffContent("/work/a.txt", "one\n"))
	if added.Changes[0].Operation != acp.DiffOperationAdd {
		t.Fatalf("changes = %+v", added.Changes)
	}
	patched(added, "+one\n")

	deleted, _ := encode(acp.ToolCallContent{Replacement: &acp.FileReplacement{Path: "/work/a.txt", OldText: new("one\n"), NewText: "ignored", Delete: true, Meta: wireMeta}})
	if deleted.Changes[0].Operation != acp.DiffOperationDelete || deleted.Meta["example.org/origin"] != "test" {
		t.Fatalf("diff = %+v", deleted)
	}
	patched(deleted, "-one\n")
	if strings.Contains(deleted.Patch.Text, "ignored") {
		t.Fatalf("the patch of a deleted file adds text:\n%s", deleted.Patch.Text)
	}

	// Text that did not change has nothing to show.
	same, data := encode(acp.ToolDiffContent("/work/a.txt", "one\n", "one\n"))
	if same.Patch != nil || strings.Contains(data, "patch") || same.Changes[0].Operation != acp.DiffOperationModify {
		t.Fatalf("unchanged file = %s", data)
	}

	// In a tool call, with other content around it.
	update := acp.UpdateToolCall("call-1", acp.WithUpdateContent([]acp.ToolCallContent{acp.ToolContent(acp.TextBlock("wrote")), acp.ToolDiffContent("/work/a.txt", "b\n", "a\n")}))
	raw, err := json.Marshal(acp.SessionNotification{SessionId: "s1", Update: update})
	if err != nil {
		t.Fatal(err)
	}
	var plain any
	if err := json.Unmarshal(raw, &plain); err != nil {
		t.Fatal(err)
	}
	acptest.ValidateV2Strict(t, "UpdateSessionNotification", plain)
	var notification acp.SessionNotification
	if err := json.Unmarshal(raw, &notification); err != nil {
		t.Fatal(err)
	}
	if content, _ := notification.Update.ToolCallUpdate.Content.Value(); len(content) != 2 || content[0].Content == nil || content[1].Diff == nil || content[1].Diff.Patch == nil {
		t.Fatalf("content = %+v", content)
	}
}

func TestPlanUpdatesOnTheWire(t *testing.T) {
	items := updateForm(t, acp.UpdatePlan(
		acp.PlanEntry{Content: "Read", Priority: acp.PlanEntryPriorityHigh, Status: acp.PlanEntryStatusCompleted},
		acp.PlanEntry{Content: "Write", Priority: acp.PlanEntryPriorityMedium, Status: acp.PlanEntryStatusInProgress, Meta: wireMeta},
		acp.PlanEntry{Content: "Test", Priority: acp.PlanEntryPriorityLow, Status: acp.PlanEntryStatusPending},
		acp.PlanEntry{Content: "Ship", Priority: acp.PlanEntryPriorityLow, Status: acp.PlanEntryStatusCancelled},
	), `{"sessionUpdate":"plan_update","plan":{"type":"items","planId":"plan","entries":[
		{"content":"Read","priority":"high","status":"completed"},{"content":"Write","priority":"medium","status":"in_progress",`+wireMetaJSON+`},
		{"content":"Test","priority":"low","status":"pending"},{"content":"Ship","priority":"low","status":"cancelled"}]}}`)
	if plan := items.PlanUpdate.Plan.Items; plan.PlanId != acp.DefaultPlanId || len(plan.Entries) != 4 || plan.Entries[1].Status != acp.PlanEntryStatusInProgress {
		t.Fatalf("plan = %+v", plan)
	}
	// A plan without entries is an empty plan, not a missing one.
	updateForm(t, acp.UpdatePlan(), `{"sessionUpdate":"plan_update","plan":{"type":"items","planId":"plan","entries":[]}}`)
	updateForm(t, acp.SessionUpdate{PlanUpdate: &acp.PlanUpdate{Plan: acp.PlanUpdateContent{Items: &acp.PlanItems{PlanId: "p2", Meta: wireMeta}}, Meta: wireMeta}},
		`{"sessionUpdate":"plan_update","plan":{"type":"items","planId":"p2","entries":[],`+wireMetaJSON+`},`+wireMetaJSON+`}`)

	markdown := updateForm(t, acp.SessionUpdate{PlanUpdate: &acp.PlanUpdate{Plan: acp.PlanUpdateContent{Markdown: &acp.PlanMarkdown{PlanId: "design", Content: "# Plan", Path: new("/work/PLAN.md"), Meta: wireMeta}}}},
		`{"sessionUpdate":"plan_update","plan":{"type":"markdown","planId":"design","content":"# Plan","path":"/work/PLAN.md",`+wireMetaJSON+`}}`)
	if plan := markdown.PlanUpdate.Plan.Markdown; plan.Content != "# Plan" || *plan.Path != "/work/PLAN.md" {
		t.Fatalf("plan = %+v", plan)
	}
	updateForm(t, acp.SessionUpdate{PlanUpdate: &acp.PlanUpdate{Plan: acp.PlanUpdateContent{Markdown: &acp.PlanMarkdown{PlanId: "design"}}}},
		`{"sessionUpdate":"plan_update","plan":{"type":"markdown","planId":"design","content":""}}`)

	const outline = `{"type":"_example.org/outline","planId":"p3","sections":["a"]}`
	unknown := updateForm(t, acp.SessionUpdate{PlanUpdate: &acp.PlanUpdate{Plan: acp.PlanUpdateContent{Other: json.RawMessage(outline)}}}, `{"sessionUpdate":"plan_update","plan":`+outline+`}`)
	if plan := unknown.PlanUpdate.Plan; plan.Items != nil || plan.Markdown != nil || string(plan.Other) != outline {
		t.Fatalf("plan = %+v", plan)
	}
	wireForm(t, "PlanUpdateContent", acp.PlanUpdateContent{Other: json.RawMessage(outline)}, outline)

	updateForm(t, acp.SessionUpdate{PlanRemoved: &acp.PlanRemoved{PlanId: "design", Meta: wireMeta}}, `{"sessionUpdate":"plan_removed","planId":"design",`+wireMetaJSON+`}`)
	unencodable(t, acp.PlanUpdateContent{}, acp.SessionUpdate{PlanUpdate: &acp.PlanUpdate{}})
}

func TestSessionUpdatesOnTheWire(t *testing.T) {
	commands := updateForm(t, acp.SessionUpdate{AvailableCommandsUpdate: &acp.AvailableCommandsUpdate{AvailableCommands: []acp.AvailableCommand{
		{Name: "review", Description: "Review the changes", Input: &acp.AvailableCommandInput{Text: &acp.TextCommandInput{Hint: "what to review"}}},
		{Name: "clear", Description: "Start over"},
	}, Meta: wireMeta}}, `{"sessionUpdate":"available_commands_update","availableCommands":[
		{"type":"command","name":"review","description":"Review the changes","input":{"type":"text","hint":"what to review"}},
		{"type":"command","name":"clear","description":"Start over"}],`+wireMetaJSON+`}`)
	if list := commands.AvailableCommandsUpdate.AvailableCommands; len(list) != 2 || list[0].Input.Text.Hint != "what to review" || list[1].Input != nil {
		t.Fatalf("commands = %+v", list)
	}
	// No commands is a list without items: the session has none any more.
	updateForm(t, acp.SessionUpdate{AvailableCommandsUpdate: &acp.AvailableCommandsUpdate{}}, `{"sessionUpdate":"available_commands_update","availableCommands":[]}`)

	options := updateForm(t, acp.SessionUpdate{ConfigOptionUpdate: &acp.ConfigOptionUpdate{ConfigOptions: []acp.SessionConfigOption{
		acp.SelectConfigOption("model", "Model", "one", acp.SessionConfigSelectOptionsUngrouped{{Value: "one", Name: "One"}, {Value: "two", Name: "Two"}}),
		{Boolean: &acp.SessionConfigOptionBoolean{ConfigId: "web", Name: "Web search"}},
	}, Meta: wireMeta}}, `{"sessionUpdate":"config_option_update","configOptions":[
		{"type":"select","configId":"model","name":"Model","category":"model","currentValue":"one","options":[{"value":"one","name":"One"},{"value":"two","name":"Two"}]},
		{"type":"boolean","configId":"web","name":"Web search","currentValue":false}],`+wireMetaJSON+`}`)
	if list := options.ConfigOptionUpdate.ConfigOptions; len(list) != 2 || list[0].Select.CurrentValue != "one" || list[1].Boolean == nil || list[1].Boolean.CurrentValue {
		t.Fatalf("options = %+v", list)
	}
	updateForm(t, acp.SessionUpdate{ConfigOptionUpdate: &acp.ConfigOptionUpdate{}}, `{"sessionUpdate":"config_option_update","configOptions":[]}`)

	info := updateForm(t, acp.SessionUpdate{SessionInfoUpdate: &acp.SessionInfoUpdate{Title: acp.PatchSet("Fix the build"), UpdatedAt: acp.PatchSet("2026-01-02T03:04:05Z"), Meta: acp.PatchSet(wireMeta)}},
		`{"sessionUpdate":"session_info_update","title":"Fix the build","updatedAt":"2026-01-02T03:04:05Z",`+wireMetaJSON+`}`)
	if title, ok := info.SessionInfoUpdate.Title.Value(); !ok || title != "Fix the build" {
		t.Fatalf("session info = %+v", info.SessionInfoUpdate)
	}
	info = updateForm(t, acp.SessionUpdate{SessionInfoUpdate: &acp.SessionInfoUpdate{Title: acp.PatchNull[string](), UpdatedAt: acp.PatchNull[string](), Meta: acp.PatchNull[acp.Meta]()}},
		`{"sessionUpdate":"session_info_update","title":null,"updatedAt":null,"_meta":null}`)
	if !info.SessionInfoUpdate.Title.IsNull() || !info.SessionInfoUpdate.UpdatedAt.IsNull() {
		t.Fatalf("session info = %+v", info.SessionInfoUpdate)
	}
	info = updateForm(t, acp.SessionUpdate{SessionInfoUpdate: &acp.SessionInfoUpdate{}}, `{"sessionUpdate":"session_info_update"}`)
	if !info.SessionInfoUpdate.Title.IsUnset() {
		t.Fatalf("session info = %+v", info.SessionInfoUpdate)
	}

	usage := updateForm(t, acp.SessionUpdate{UsageUpdate: &acp.UsageUpdate{Used: acp.PatchSet(int64(1200)), Size: acp.PatchSet(int64(200000)), Cost: acp.PatchSet(acp.Cost{Amount: 0.25, Currency: "USD", Meta: wireMeta}), Meta: acp.PatchSet(wireMeta)}},
		`{"sessionUpdate":"usage_update","used":1200,"size":200000,"cost":{"amount":0.25,"currency":"USD",`+wireMetaJSON+`},`+wireMetaJSON+`}`)
	if cost, ok := usage.UsageUpdate.Cost.Value(); !ok || cost.Amount != 0.25 || cost.Currency != "USD" || *usage.UsageUpdate.Used.Ptr() != 1200 {
		t.Fatalf("usage = %+v", usage.UsageUpdate)
	}
	// Nothing used is a number, not a missing one.
	updateForm(t, acp.SessionUpdate{UsageUpdate: &acp.UsageUpdate{Used: acp.PatchSet(int64(0)), Cost: acp.PatchSet(acp.Cost{Currency: "EUR"})}},
		`{"sessionUpdate":"usage_update","used":0,"cost":{"amount":0,"currency":"EUR"}}`)
	updateForm(t, acp.SessionUpdate{UsageUpdate: &acp.UsageUpdate{Used: acp.PatchNull[int64](), Size: acp.PatchNull[int64](), Cost: acp.PatchNull[acp.Cost](), Meta: acp.PatchNull[acp.Meta]()}},
		`{"sessionUpdate":"usage_update","used":null,"size":null,"cost":null,"_meta":null}`)
	updateForm(t, acp.SessionUpdate{UsageUpdate: &acp.UsageUpdate{}}, `{"sessionUpdate":"usage_update"}`)

	for _, severity := range []acp.NoticeSeverity{acp.NoticeSeverityInfo, acp.NoticeSeverityWarning, acp.NoticeSeverityError} {
		notice := updateForm(t, acp.SessionUpdate{Notice: &acp.Notice{Severity: severity, Title: "Rate limited", Description: new("Retrying in 5s"), Meta: wireMeta}},
			`{"sessionUpdate":"notice","severity":"`+string(severity)+`","title":"Rate limited","description":"Retrying in 5s",`+wireMetaJSON+`}`)
		if notice.Notice.Severity != severity || *notice.Notice.Description != "Retrying in 5s" {
			t.Fatalf("notice = %+v", notice.Notice)
		}
	}
	updateForm(t, acp.SessionUpdate{Notice: &acp.Notice{Severity: acp.NoticeSeverityInfo, Title: "Saved"}}, `{"sessionUpdate":"notice","severity":"info","title":"Saved"}`)

	updateForm(t, acp.SessionUpdate{ReplayComplete: &acp.ReplayComplete{}}, `{"sessionUpdate":"replay_complete"}`)
	updateForm(t, acp.SessionUpdate{ReplayComplete: &acp.ReplayComplete{Meta: wireMeta}}, `{"sessionUpdate":"replay_complete",`+wireMetaJSON+`}`)

	updateForm(t, acp.SessionUpdate{CursorUpdate: &acp.CursorUpdate{
		CursorId: "c1", Capabilities: acp.PatchSet(acp.CursorCapabilities{Fork: &acp.Capability{}}),
		Anchor: &acp.CursorAnchor{Type: "agent_message", MessageId: "m", Position: "after"},
	}}, `{"sessionUpdate":"cursor_update","cursorId":"c1","capabilities":{"fork":{}},"anchor":{"type":"agent_message","messageId":"m","position":"after"}}`)
	updateForm(t, acp.SessionUpdate{CursorUpdate: &acp.CursorUpdate{CursorId: "c1", Capabilities: acp.PatchNull[acp.CursorCapabilities]()}}, `{"sessionUpdate":"cursor_update","cursorId":"c1","capabilities":null}`)

	// Updates this package does not model reach the client as they came.
	for _, unknown := range []string{
		`{"sessionUpdate":"terminal_update","terminalId":"term-1","command":"go test ./...","cwd":"/work"}`,
		`{"sessionUpdate":"_example.org/progress","done":9007199254740993,"of":[1,2]}`,
	} {
		other := updateForm(t, acp.SessionUpdate{Other: json.RawMessage(unknown)}, unknown)
		if string(other.Other) != unknown {
			t.Fatalf("unknown update = %s, want %s", other.Other, unknown)
		}
	}

	unencodable(t, acp.SessionUpdate{}, acp.SessionNotification{SessionId: "s1"})
	if kind := (acp.SessionUpdate{}).Kind(); kind != "" {
		t.Fatalf("kind of no update = %q", kind)
	}
	refused[acp.SessionUpdate](t, `"notice"`, `{"sessionUpdate":7}`, `{"sessionUpdate":"notice","title":7}`, `{"sessionUpdate":"usage_update","used":"much"}`,
		`{"sessionUpdate":"state_update","state":{}}`, `{"sessionUpdate":"tool_call_update","toolCallId":"c","content":{}}`, `{"sessionUpdate":"plan_update","plan":[]}`,
		`{"sessionUpdate":"available_commands_update","availableCommands":{}}`, `{"sessionUpdate":"config_option_update","configOptions":[7]}`)
}

func TestInitializeOnTheWire(t *testing.T) {
	request := wireForm(t, "InitializeRequest", acp.InitializeRequest{
		ProtocolVersion: acp.ProtocolVersionNumber,
		Info:            acp.Implementation{Name: "client", Title: new("Client"), Version: "1.2.3", Meta: wireMeta},
		Capabilities: &acp.ClientCapabilities{
			Auth:        &acp.ClientAuthCapabilities{Terminal: &acp.Capability{}, Meta: wireMeta},
			Elicitation: &acp.ElicitationCapabilities{Form: &acp.Capability{}, Url: &acp.Capability{Meta: wireMeta}},
			Meta:        wireMeta,
		},
		Meta: wireMeta,
	}, `{"protocolVersion":2,"info":{"name":"client","title":"Client","version":"1.2.3",`+wireMetaJSON+`},
		"capabilities":{"auth":{"terminal":{},`+wireMetaJSON+`},"elicitation":{"form":{},"url":{`+wireMetaJSON+`}},`+wireMetaJSON+`},`+wireMetaJSON+`}`)
	if request.ProtocolVersion != 2 || *request.Info.Title != "Client" || request.Capabilities.Elicitation.Url == nil || request.Capabilities.Auth.Terminal == nil {
		t.Fatalf("request = %+v", request)
	}
	wireForm(t, "InitializeRequest", acp.InitializeRequest{ProtocolVersion: 2, Info: acp.Implementation{Name: "client", Version: "1"}}, `{"protocolVersion":2,"info":{"name":"client","version":"1"}}`)
	wireForm(t, "InitializeRequest", acp.InitializeRequest{ProtocolVersion: 2, Info: acp.Implementation{Name: "client", Version: "1"}, Capabilities: &acp.ClientCapabilities{}},
		`{"protocolVersion":2,"info":{"name":"client","version":"1"},"capabilities":{}}`)

	response := wireForm(t, "InitializeResponse", acp.InitializeResponse{
		ProtocolVersion: acp.ProtocolVersionNumber,
		Info:            acp.Implementation{Name: "agent", Version: "1"},
		Capabilities: &acp.AgentCapabilities{
			Session: &acp.SessionCapabilities{
				Prompt:                &acp.PromptCapabilities{Image: &acp.Capability{}, Audio: &acp.Capability{}, EmbeddedContext: &acp.Capability{}},
				Mcp:                   &acp.McpCapabilities{Stdio: &acp.Capability{}, Http: &acp.Capability{}},
				Delete:                &acp.Capability{},
				AdditionalDirectories: &acp.Capability{},
				SystemPrompt:          &acp.SessionSystemPromptCapabilities{Mode: &acp.SessionSystemPromptModeCapabilities{Override: &acp.Capability{}}},
				Fork:                  &acp.Capability{},
				Title:                 &acp.Capability{Meta: wireMeta},
				Meta:                  wireMeta,
			},
			Auth: &acp.AgentAuthCapabilities{Status: &acp.Capability{}},
		},
		AuthMethods: []acp.AuthMethod{
			{Agent: &acp.AuthMethodAgent{MethodId: "agent", Name: "Agent login", Description: new("Opens the browser"), Meta: wireMeta}},
			{Terminal: &acp.AuthMethodTerminal{MethodId: "tty", Name: "Terminal login", Description: new("Runs the login command"), Args: []string{"login"}, Env: []acp.EnvVariable{{Name: "TERM", Value: "xterm", Meta: wireMeta}}}},
		},
		Meta: wireMeta,
	}, `{"protocolVersion":2,"info":{"name":"agent","version":"1"},"capabilities":{
		"session":{"prompt":{"image":{},"audio":{},"embeddedContext":{}},"mcp":{"stdio":{},"http":{}},"delete":{},"additionalDirectories":{},
			"systemPrompt":{"mode":{"override":{}}},"fork":{},"title":{`+wireMetaJSON+`},`+wireMetaJSON+`},
		"auth":{"status":{}}},
		"authMethods":[{"type":"agent","methodId":"agent","name":"Agent login","description":"Opens the browser",`+wireMetaJSON+`},
			{"type":"terminal","methodId":"tty","name":"Terminal login","description":"Runs the login command","args":["login"],"env":[{"name":"TERM","value":"xterm",`+wireMetaJSON+`}]}],`+wireMetaJSON+`}`)
	session := response.Capabilities.Session
	if session.Prompt.EmbeddedContext == nil || session.Mcp.Http == nil || session.SystemPrompt.Mode.Override == nil || session.Fork == nil || session.Title == nil || response.Capabilities.Auth.Status == nil {
		t.Fatalf("capabilities = %+v", session)
	}
	if methods := response.AuthMethods; len(methods) != 2 || methods[0].ID() != "agent" || methods[1].ID() != "tty" || methods[1].Terminal.Env[0].Value != "xterm" {
		t.Fatalf("auth methods = %+v", methods)
	}
	// An agent always says how to log in, if only that there is no way.
	bare := wireForm(t, "InitializeResponse", acp.InitializeResponse{ProtocolVersion: 2, Info: acp.Implementation{Name: "agent", Version: "1"}},
		`{"protocolVersion":2,"info":{"name":"agent","version":"1"},"authMethods":[]}`)
	if bare.Capabilities != nil {
		t.Fatalf("capabilities = %+v", bare.Capabilities)
	}
	wireForm(t, "InitializeResponse", acp.InitializeResponse{ProtocolVersion: 2, Info: acp.Implementation{Name: "agent", Version: "1"}, Capabilities: &acp.AgentCapabilities{Session: &acp.SessionCapabilities{}}},
		`{"protocolVersion":2,"info":{"name":"agent","version":"1"},"capabilities":{"session":{}},"authMethods":[]}`)

	wireForm(t, "UnsupportedProtocolVersionErrorData", acp.UnsupportedProtocolVersionErrorData{Requested: 3, Supported: []acp.ProtocolVersion{2}, Meta: wireMeta},
		`{"requested":3,"supported":[2],`+wireMetaJSON+`}`)
	refused[acp.InitializeRequest](t, `{"protocolVersion":"2"}`, `{"protocolVersion":2,"info":"client"}`, `{"protocolVersion":2,"capabilities":[]}`)
}

func TestAuthenticationOnTheWire(t *testing.T) {
	agent := wireForm(t, "AuthMethod", acp.AuthMethod{Agent: &acp.AuthMethodAgent{MethodId: "agent", Name: "Agent login"}}, `{"type":"agent","methodId":"agent","name":"Agent login"}`)
	if agent.Agent == nil || agent.Terminal != nil || agent.ID() != "agent" {
		t.Fatalf("agent method = %+v", agent)
	}
	terminal := wireForm(t, "AuthMethod", acp.AuthMethod{Terminal: &acp.AuthMethodTerminal{MethodId: "tty", Name: "Terminal login", Meta: wireMeta}}, `{"type":"terminal","methodId":"tty","name":"Terminal login",`+wireMetaJSON+`}`)
	if terminal.Terminal == nil || terminal.Agent != nil || terminal.ID() != "tty" {
		t.Fatalf("terminal method = %+v", terminal)
	}
	const key = `{"type":"env_var","methodId":"key","name":"API key","vars":[{"name":"EXAMPLE_API_KEY"}]}`
	if other := wireForm(t, "AuthMethod", acp.AuthMethod{Other: json.RawMessage(key)}, key); other.ID() != "key" || string(other.Other) != key {
		t.Fatalf("unknown method = %+v", other)
	}
	unencodable(t, acp.AuthMethod{})
	refused[acp.AuthMethod](t, `"agent"`, `{"type":[]}`, `{"type":"agent","methodId":7}`)

	wireForm(t, "LoginAuthRequest", acp.LoginRequest{MethodId: "agent", Meta: wireMeta}, `{"methodId":"agent",`+wireMetaJSON+`}`)
	wireForm(t, "LoginAuthResponse", acp.LoginResponse{}, `{}`)
	wireForm(t, "LoginAuthResponse", acp.LoginResponse{Meta: wireMeta}, `{`+wireMetaJSON+`}`)
	wireForm(t, "LogoutAuthRequest", acp.LogoutRequest{}, `{}`)
	wireForm(t, "LogoutAuthRequest", acp.LogoutRequest{Meta: wireMeta}, `{`+wireMetaJSON+`}`)
	wireForm(t, "LogoutAuthResponse", acp.LogoutResponse{}, `{}`)
	wireForm(t, "LogoutAuthResponse", acp.LogoutResponse{Meta: wireMeta}, `{`+wireMetaJSON+`}`)
	wireForm(t, "AuthStatusRequest", acp.AuthStatusRequest{}, `{}`)
	wireForm(t, "AuthStatusRequest", acp.AuthStatusRequest{Meta: wireMeta}, `{`+wireMetaJSON+`}`)
	status := wireForm(t, "AuthStatusResponse", acp.AuthStatusResponse{State: acp.AuthStateAuthenticated, Accounts: []acp.AuthAccount{
		{Label: "Work", Description: new("Single sign-on"), Active: new(true), Name: new("Ada"), Email: new("ada@example.org"), Organization: new("Example"), Meta: wireMeta},
		{Label: "Personal", Active: new(false)},
	}, Meta: wireMeta}, `{"state":"authenticated","accounts":[
		{"label":"Work","description":"Single sign-on","active":true,"name":"Ada","email":"ada@example.org","organization":"Example",`+wireMetaJSON+`},
		{"label":"Personal","active":false}],`+wireMetaJSON+`}`)
	if accounts := status.Accounts; len(accounts) != 2 || !*accounts[0].Active || *accounts[1].Active || *accounts[0].Email != "ada@example.org" {
		t.Fatalf("accounts = %+v", accounts)
	}
	for _, state := range []acp.AuthState{acp.AuthStateAuthenticated, acp.AuthStateUnauthenticated, acp.AuthStateNotRequired, acp.AuthStateUnknown} {
		wireForm(t, "AuthStatusResponse", acp.AuthStatusResponse{State: state}, `{"state":"`+string(state)+`"}`)
	}
}

func TestMcpServersOnTheWire(t *testing.T) {
	stdio := wireForm(t, "McpServer", acp.McpServer{Stdio: &acp.McpServerStdio{Name: "tools", Command: "/bin/tools", Args: []string{"serve", "--stdio"}, Env: []acp.EnvVariable{{Name: "A", Value: "1"}, {Name: "B", Value: "", Meta: wireMeta}}, Meta: wireMeta}},
		`{"type":"stdio","name":"tools","command":"/bin/tools","args":["serve","--stdio"],"env":[{"name":"A","value":"1"},{"name":"B","value":"",`+wireMetaJSON+`}],`+wireMetaJSON+`}`)
	if stdio.Type() != "stdio" || stdio.Http != nil || stdio.Stdio.Command != "/bin/tools" || !slices.Equal(stdio.Stdio.Args, []string{"serve", "--stdio"}) || stdio.Stdio.Env[1].Name != "B" {
		t.Fatalf("stdio server = %+v", stdio.Stdio)
	}
	wireForm(t, "McpServer", acp.McpServer{Stdio: &acp.McpServerStdio{Name: "tools", Command: "/bin/tools"}}, `{"type":"stdio","name":"tools","command":"/bin/tools"}`)

	remote := wireForm(t, "McpServer", acp.McpServer{Http: &acp.McpServerHttp{Name: "web", Url: "https://example.org/mcp", Headers: []acp.HttpHeader{{Name: "Authorization", Value: "Bearer x", Meta: wireMeta}}, Meta: wireMeta}},
		`{"type":"http","name":"web","url":"https://example.org/mcp","headers":[{"name":"Authorization","value":"Bearer x",`+wireMetaJSON+`}],`+wireMetaJSON+`}`)
	if remote.Type() != "http" || remote.Stdio != nil || remote.Http.Headers[0].Value != "Bearer x" {
		t.Fatalf("http server = %+v", remote.Http)
	}
	wireForm(t, "McpServer", acp.McpServer{Http: &acp.McpServerHttp{Name: "web", Url: "https://example.org/mcp"}}, `{"type":"http","name":"web","url":"https://example.org/mcp"}`)

	// A transport this package does not model is kept, so that an agent can
	// tell the client that it does not support it.
	const hosted = `{"type":"acp","name":"host","serverId":"srv-1"}`
	if other := wireForm(t, "McpServer", acp.McpServer{Other: json.RawMessage(hosted)}, hosted); other.Type() != "acp" || string(other.Other) != hosted {
		t.Fatalf("unknown server = %+v", other)
	}
	if kind := (acp.McpServer{}).Type(); kind != "" {
		t.Fatalf("type of no server = %q", kind)
	}
	unencodable(t, acp.McpServer{})
	refused[acp.McpServer](t, `"stdio"`, `{"type":7}`, `{"type":"stdio","name":"tools","command":"/bin/tools","args":"serve"}`, `{"type":"http","name":"web","url":7}`)
}

func TestSessionRequestsOnTheWire(t *testing.T) {
	const (
		serversJSON = `"mcpServers":[{"type":"stdio","name":"tools","command":"/bin/tools"},{"type":"http","name":"web","url":"https://example.org/mcp"}]`
		optionsJSON = `"configOptions":[{"type":"boolean","configId":"web","name":"Web search","currentValue":true}]`
		commandJSON = `"availableCommands":[{"type":"command","name":"clear","description":"Start over"}]`
	)
	servers := []acp.McpServer{{Stdio: &acp.McpServerStdio{Name: "tools", Command: "/bin/tools"}}, {Http: &acp.McpServerHttp{Name: "web", Url: "https://example.org/mcp"}}}
	options := []acp.SessionConfigOption{{Boolean: &acp.SessionConfigOptionBoolean{ConfigId: "web", Name: "Web search", CurrentValue: true}}}
	commands := []acp.AvailableCommand{{Name: "clear", Description: "Start over"}}
	system := func(mode acp.SystemPromptMode) *acp.SystemPrompt {
		return &acp.SystemPrompt{Mode: mode, Content: []acp.ContentBlock{acp.TextBlock("Be brief.")}, Meta: wireMeta}
	}

	created := wireForm(t, "NewSessionRequest", acp.NewSessionRequest{Cwd: "/work", AdditionalDirectories: []string{"/lib", "/data"}, McpServers: servers, SystemPrompt: system(acp.SystemPromptModeAppend), Meta: wireMeta},
		`{"cwd":"/work","additionalDirectories":["/lib","/data"],`+serversJSON+`,"systemPrompt":{"mode":"append","content":[{"type":"text","text":"Be brief."}],`+wireMetaJSON+`},`+wireMetaJSON+`}`)
	if created.Cwd != "/work" || len(created.McpServers) != 2 || created.McpServers[1].Http == nil || created.SystemPrompt.Mode != acp.SystemPromptModeAppend || created.SystemPrompt.Content[0].Text.Text != "Be brief." {
		t.Fatalf("session/new = %+v", created)
	}
	wireForm(t, "NewSessionRequest", acp.NewSessionRequest{Cwd: "/work"}, `{"cwd":"/work"}`)
	wireForm(t, "NewSessionResponse", acp.NewSessionResponse{SessionId: "s1", ConfigOptions: options, AvailableCommands: commands, Meta: wireMeta}, `{"sessionId":"s1",`+optionsJSON+`,`+commandJSON+`,`+wireMetaJSON+`}`)
	wireForm(t, "NewSessionResponse", acp.NewSessionResponse{SessionId: "s1"}, `{"sessionId":"s1"}`)

	resumed := wireForm(t, "ResumeSessionRequest", acp.ResumeSessionRequest{SessionId: "s1", Cwd: "/work", AdditionalDirectories: []string{"/lib"}, McpServers: servers,
		ReplayFrom: &acp.ReplayFrom{Start: &acp.ReplayFromStart{}}, SystemPrompt: system(acp.SystemPromptModeOverride), Meta: wireMeta},
		`{"sessionId":"s1","cwd":"/work","additionalDirectories":["/lib"],`+serversJSON+`,"replayFrom":{"type":"start"},
		"systemPrompt":{"mode":"override","content":[{"type":"text","text":"Be brief."}],`+wireMetaJSON+`},`+wireMetaJSON+`}`)
	if resumed.ReplayFrom.Start == nil || resumed.SystemPrompt.Mode != acp.SystemPromptModeOverride {
		t.Fatalf("session/resume = %+v", resumed)
	}
	if plain := wireForm(t, "ResumeSessionRequest", acp.ResumeSessionRequest{SessionId: "s1", Cwd: "/work"}, `{"sessionId":"s1","cwd":"/work"}`); plain.ReplayFrom != nil {
		t.Fatalf("session/resume = %+v", plain)
	}
	wireForm(t, "ReplayFrom", acp.ReplayFrom{Start: &acp.ReplayFromStart{Meta: wireMeta}}, `{"type":"start",`+wireMetaJSON+`}`)
	const cursor = `{"type":"_example.org/cursor","cursorId":"c1"}`
	if from := wireForm(t, "ReplayFrom", acp.ReplayFrom{Other: json.RawMessage(cursor)}, cursor); from.Start != nil || string(from.Other) != cursor {
		t.Fatalf("unknown replay position = %+v", from)
	}
	wireForm(t, "ResumeSessionResponse", acp.ResumeSessionResponse{ConfigOptions: options, AvailableCommands: commands, Meta: wireMeta}, `{`+optionsJSON+`,`+commandJSON+`,`+wireMetaJSON+`}`)
	wireForm(t, "ResumeSessionResponse", acp.ResumeSessionResponse{}, `{}`)

	forked := wireForm(t, "ForkSessionRequest", acp.ForkSessionRequest{SessionId: "s1", CursorId: new("c1"), Cwd: "/work", AdditionalDirectories: []string{"/lib"}, McpServers: servers, SystemPrompt: system(acp.SystemPromptModeAppend), Meta: wireMeta},
		`{"sessionId":"s1","cursorId":"c1","cwd":"/work","additionalDirectories":["/lib"],`+serversJSON+`,"systemPrompt":{"mode":"append","content":[{"type":"text","text":"Be brief."}],`+wireMetaJSON+`},`+wireMetaJSON+`}`)
	if *forked.CursorId != "c1" {
		t.Fatalf("session/fork = %+v", forked)
	}
	wireForm(t, "ForkSessionRequest", acp.ForkSessionRequest{SessionId: "s1", Cwd: "/work"}, `{"sessionId":"s1","cwd":"/work"}`)
	wireForm(t, "ForkSessionResponse", acp.ForkSessionResponse{SessionId: "s2", ConfigOptions: options, AvailableCommands: commands, Meta: wireMeta}, `{"sessionId":"s2",`+optionsJSON+`,`+commandJSON+`,`+wireMetaJSON+`}`)
	wireForm(t, "ForkSessionResponse", acp.ForkSessionResponse{SessionId: "s2"}, `{"sessionId":"s2"}`)

	wireForm(t, "CloseSessionRequest", acp.CloseSessionRequest{SessionId: "s1", Meta: wireMeta}, `{"sessionId":"s1",`+wireMetaJSON+`}`)
	wireForm(t, "CloseSessionResponse", acp.CloseSessionResponse{}, `{}`)
	wireForm(t, "CloseSessionResponse", acp.CloseSessionResponse{Meta: wireMeta}, `{`+wireMetaJSON+`}`)
	wireForm(t, "DeleteSessionRequest", acp.DeleteSessionRequest{SessionId: "s1", Meta: wireMeta}, `{"sessionId":"s1",`+wireMetaJSON+`}`)
	wireForm(t, "DeleteSessionResponse", acp.DeleteSessionResponse{}, `{}`)
	wireForm(t, "DeleteSessionResponse", acp.DeleteSessionResponse{Meta: wireMeta}, `{`+wireMetaJSON+`}`)
	wireForm(t, "SetSessionTitleRequest", acp.SetSessionTitleRequest{SessionId: "s1", Title: "Fix the build", Meta: wireMeta}, `{"sessionId":"s1","title":"Fix the build",`+wireMetaJSON+`}`)
	wireForm(t, "SetSessionTitleResponse", acp.SetSessionTitleResponse{Title: "Fix the build", Meta: wireMeta}, `{"title":"Fix the build",`+wireMetaJSON+`}`)

	wireForm(t, "ListSessionsRequest", acp.ListSessionsRequest{Cwd: new("/work"), Cursor: new("page-2"), Meta: wireMeta}, `{"cwd":"/work","cursor":"page-2",`+wireMetaJSON+`}`)
	wireForm(t, "ListSessionsRequest", acp.ListSessionsRequest{}, `{}`)
	listed := wireForm(t, "ListSessionsResponse", acp.ListSessionsResponse{Sessions: []acp.SessionInfo{
		{SessionId: "s1", Cwd: "/work", AdditionalDirectories: []string{"/lib"}, Title: new("Fix the build"), UpdatedAt: new("2026-01-02T03:04:05Z"), Meta: wireMeta},
		{SessionId: "s2", Cwd: "/other"},
	}, NextCursor: new("page-3"), Meta: wireMeta}, `{"sessions":[
		{"sessionId":"s1","cwd":"/work","additionalDirectories":["/lib"],"title":"Fix the build","updatedAt":"2026-01-02T03:04:05Z",`+wireMetaJSON+`},
		{"sessionId":"s2","cwd":"/other"}],"nextCursor":"page-3",`+wireMetaJSON+`}`)
	if sessions := listed.Sessions; len(sessions) != 2 || *sessions[0].Title != "Fix the build" || sessions[1].Title != nil || *listed.NextCursor != "page-3" {
		t.Fatalf("session/list = %+v", listed)
	}
	// No sessions is a list without items.
	wireForm(t, "ListSessionsResponse", acp.ListSessionsResponse{}, `{"sessions":[]}`)

	prompt := wireForm(t, "PromptRequest", acp.PromptRequest{SessionId: "s1", Prompt: []acp.ContentBlock{acp.TextBlock("Look at this"), acp.ResourceLinkBlock("a.go", "file:///work/a.go")}, IdempotencyKey: new("key-1"), Meta: wireMeta},
		`{"sessionId":"s1","prompt":[{"type":"text","text":"Look at this"},{"type":"resource_link","name":"a.go","uri":"file:///work/a.go"}],"idempotencyKey":"key-1",`+wireMetaJSON+`}`)
	if len(prompt.Prompt) != 2 || prompt.Prompt[1].ResourceLink == nil || *prompt.IdempotencyKey != "key-1" {
		t.Fatalf("session/prompt = %+v", prompt)
	}
	if keyless := wireForm(t, "PromptRequest", acp.PromptRequest{SessionId: "s1", Prompt: []acp.ContentBlock{acp.TextBlock("hi")}}, `{"sessionId":"s1","prompt":[{"type":"text","text":"hi"}]}`); keyless.IdempotencyKey != nil {
		t.Fatalf("session/prompt = %+v", keyless)
	}
	wireForm(t, "PromptResponse", acp.PromptResponse{MessageId: "m1", Meta: wireMeta}, `{"messageId":"m1",`+wireMetaJSON+`}`)
	wireForm(t, "CancelSessionNotification", acp.CancelNotification{SessionId: "s1", Meta: wireMeta}, `{"sessionId":"s1",`+wireMetaJSON+`}`)
	wireForm(t, "SessionNotFoundErrorData", acp.SessionNotFoundErrorData{SessionId: "s1", Meta: wireMeta}, `{"sessionId":"s1",`+wireMetaJSON+`}`)

	refused[acp.NewSessionRequest](t, `{"cwd":7}`, `{"cwd":"/work","mcpServers":{}}`, `{"cwd":"/work","systemPrompt":"Be brief."}`)
	refused[acp.ResumeSessionRequest](t, `{"sessionId":"s1","cwd":"/work","replayFrom":"start"}`)
	refused[acp.PromptRequest](t, `{"sessionId":"s1","prompt":"hi"}`, `{"sessionId":"s1","prompt":[{"type":"text","text":"hi"}],"idempotencyKey":7}`)
}

func TestConfigOptionsOnTheWire(t *testing.T) {
	grouped := acp.SessionConfigSelectOptionsGrouped{
		{GroupId: "fast", Name: "Fast", Options: []acp.SessionConfigSelectOption{{Value: "one", Name: "One", Description: new("Small"), Meta: wireMeta}}, Meta: wireMeta},
		{GroupId: "smart", Name: "Smart", Options: []acp.SessionConfigSelectOption{{Value: "two", Name: "Two"}, {Value: "three", Name: "Three"}}},
	}
	model := wireForm(t, "SessionConfigOption", acp.SessionConfigOption{Select: &acp.SessionConfigOptionSelect{
		ConfigId: "model", Name: "Model", Description: new("The model to use"), Category: new(acp.SessionConfigOptionCategoryModel), CurrentValue: "two",
		Options: acp.SessionConfigSelectOptions{Grouped: &grouped}, Meta: wireMeta,
	}}, `{"type":"select","configId":"model","name":"Model","description":"The model to use","category":"model","currentValue":"two","options":[
		{"groupId":"fast","name":"Fast","options":[{"value":"one","name":"One","description":"Small",`+wireMetaJSON+`}],`+wireMetaJSON+`},
		{"groupId":"smart","name":"Smart","options":[{"value":"two","name":"Two"},{"value":"three","name":"Three"}]}],`+wireMetaJSON+`}`)
	if model.ID() != "model" || model.Select.Options.Grouped == nil || model.Select.Options.Ungrouped != nil || *model.Select.Category != acp.SessionConfigOptionCategoryModel {
		t.Fatalf("grouped select = %+v", model.Select)
	}
	if values := acp.ConfigValues(model.Select.Options); len(values) != 3 || values[0].Value != "one" || values[2].Value != "three" {
		t.Fatalf("values across groups = %+v", values)
	}

	flat := wireForm(t, "SessionConfigOption", acp.SelectConfigOption("effort", "Effort", "high", acp.SessionConfigSelectOptionsUngrouped{{Value: "low", Name: "Low"}, {Value: "high", Name: "High", Description: new("Thinks longer")}}),
		`{"type":"select","configId":"effort","name":"Effort","currentValue":"high","options":[{"value":"low","name":"Low"},{"value":"high","name":"High","description":"Thinks longer"}]}`)
	if flat.Select.Options.Ungrouped == nil || flat.Select.Options.Grouped != nil || len(acp.ConfigValues(flat.Select.Options)) != 2 {
		t.Fatalf("flat select = %+v", flat.Select)
	}
	for _, category := range []acp.SessionConfigOptionCategory{acp.SessionConfigOptionCategoryMode, acp.SessionConfigOptionCategoryModel, acp.SessionConfigOptionCategoryModelConfig, acp.SessionConfigOptionCategorySpeed, acp.SessionConfigOptionCategoryThoughtLevel, "_example.org/other"} {
		option := acp.SelectConfigOption("x", "X", "a", acp.SessionConfigSelectOptionsUngrouped{{Value: "a", Name: "A"}})
		option.Select.Category = &category
		wireForm(t, "SessionConfigOption", option, `{"type":"select","configId":"x","name":"X","category":"`+string(category)+`","currentValue":"a","options":[{"value":"a","name":"A"}]}`)
	}

	mode := wireForm(t, "SessionConfigOption", acp.ModeConfigOption([]acp.ModeInfo{{ID: "agent", Name: "Agent", Description: "Acts"}, {ID: "plan", Name: "Plan", Description: "Plans first"}}, "", "agent"),
		`{"type":"select","configId":"mode","name":"Mode","category":"mode","currentValue":"agent","options":[{"value":"agent","name":"Agent","description":"Acts"},{"value":"plan","name":"Plan","description":"Plans first"}]}`)
	if mode.ID() != acp.ModeConfigID {
		t.Fatalf("mode option = %+v", mode.Select)
	}
	if current := acp.ModeConfigOption([]acp.ModeInfo{{ID: "agent", Name: "Agent"}, {ID: "plan", Name: "Plan"}}, "plan", "agent").Select.CurrentValue; current != "plan" {
		t.Fatalf("current mode = %q", current)
	}

	toggle := wireForm(t, "SessionConfigOption", acp.SessionConfigOption{Boolean: &acp.SessionConfigOptionBoolean{ConfigId: "web", Name: "Web search", Description: new("Let the agent search"), Category: new(acp.SessionConfigOptionCategory("_example.org/tools")), CurrentValue: true, Meta: wireMeta}},
		`{"type":"boolean","configId":"web","name":"Web search","description":"Let the agent search","category":"_example.org/tools","currentValue":true,`+wireMetaJSON+`}`)
	if toggle.ID() != "web" || !toggle.Boolean.CurrentValue {
		t.Fatalf("boolean option = %+v", toggle.Boolean)
	}
	// Off is a value of its own.
	wireForm(t, "SessionConfigOption", acp.SessionConfigOption{Boolean: &acp.SessionConfigOptionBoolean{ConfigId: "web", Name: "Web search"}}, `{"type":"boolean","configId":"web","name":"Web search","currentValue":false}`)

	const slider = `{"type":"_example.org/number","configId":"temperature","name":"Temperature","currentValue":0.5}`
	if other := wireForm(t, "SessionConfigOption", acp.SessionConfigOption{Other: json.RawMessage(slider)}, slider); other.ID() != "temperature" || string(other.Other) != slider {
		t.Fatalf("unknown option = %+v", other)
	}
	unencodable(t, acp.SessionConfigOption{})
	refused[acp.SessionConfigOption](t, `"select"`, `{"type":true}`, `{"type":"select","configId":"m","name":"M","currentValue":"a","options":{}}`, `{"type":"boolean","configId":"w","name":"W","currentValue":"yes"}`)

	// Setting an option names the session, the option and the value.
	chosen := wireForm(t, "SetSessionConfigOptionRequest", acp.SetSessionConfigOptionRequest{ValueId: &acp.SetSessionConfigOptionValueId{SessionId: "s1", ConfigId: "model", Value: "two", Meta: wireMeta}},
		`{"type":"id","sessionId":"s1","configId":"model","value":"two",`+wireMetaJSON+`}`)
	if session, option := chosen.Target(); session != "s1" || option != "model" || chosen.ValueId.Value != "two" {
		t.Fatalf("select request = %+v", chosen)
	}
	for _, on := range []bool{true, false} {
		value := "false"
		if on {
			value = "true"
		}
		switched := wireForm(t, "SetSessionConfigOptionRequest", acp.SetSessionConfigOptionRequest{Boolean: &acp.SetSessionConfigOptionBoolean{SessionId: "s1", ConfigId: "web", Value: on}},
			`{"type":"boolean","sessionId":"s1","configId":"web","value":`+value+`}`)
		if session, option := switched.Target(); session != "s1" || option != "web" || switched.Boolean.Value != on {
			t.Fatalf("boolean request = %+v", switched)
		}
	}
	const number = `{"type":"_example.org/number","sessionId":"s1","configId":"temperature","value":0.5}`
	other := wireForm(t, "SetSessionConfigOptionRequest", acp.SetSessionConfigOptionRequest{Other: json.RawMessage(number)}, number)
	if session, option := other.Target(); session != "s1" || option != "temperature" {
		t.Fatalf("unknown request = %+v", other)
	}
	unencodable(t, acp.SetSessionConfigOptionRequest{})
	refused[acp.SetSessionConfigOptionRequest](t, `[]`, `{"type":"id","sessionId":"s1","configId":"model","value":2}`, `{"type":"boolean","sessionId":"s1","configId":"web","value":"on"}`)

	wireForm(t, "SetSessionConfigOptionResponse", acp.SetSessionConfigOptionResponse{ConfigOptions: []acp.SessionConfigOption{{Boolean: &acp.SessionConfigOptionBoolean{ConfigId: "web", Name: "Web search", CurrentValue: true}}}, Meta: wireMeta},
		`{"configOptions":[{"type":"boolean","configId":"web","name":"Web search","currentValue":true}],`+wireMetaJSON+`}`)
	wireForm(t, "SetSessionConfigOptionResponse", acp.SetSessionConfigOptionResponse{}, `{"configOptions":[]}`)
}

func TestCommandsOnTheWire(t *testing.T) {
	command := wireForm(t, "AvailableCommand", acp.AvailableCommand{Name: "review", Description: "Review the changes", Input: &acp.AvailableCommandInput{Text: &acp.TextCommandInput{Hint: "what to review", Meta: wireMeta}}, Meta: wireMeta},
		`{"type":"command","name":"review","description":"Review the changes","input":{"type":"text","hint":"what to review",`+wireMetaJSON+`},`+wireMetaJSON+`}`)
	if command.Name != "review" || command.Description != "Review the changes" || command.Input.Text.Hint != "what to review" {
		t.Fatalf("command = %+v", command)
	}
	if plain := wireForm(t, "AvailableCommand", acp.AvailableCommand{Name: "clear", Description: "Start over"}, `{"type":"command","name":"clear","description":"Start over"}`); plain.Input != nil {
		t.Fatalf("command = %+v", plain)
	}
	const choice = `{"type":"_example.org/choice","options":["a","b"]}`
	picked := wireForm(t, "AvailableCommand", acp.AvailableCommand{Name: "pick", Description: "Pick one", Input: &acp.AvailableCommandInput{Other: json.RawMessage(choice)}},
		`{"type":"command","name":"pick","description":"Pick one","input":`+choice+`}`)
	if picked.Input.Text != nil || string(picked.Input.Other) != choice {
		t.Fatalf("command input = %+v", picked.Input)
	}
	wireForm(t, "AvailableCommandInput", acp.AvailableCommandInput{Text: &acp.TextCommandInput{Hint: "path"}}, `{"type":"text","hint":"path"}`)
	wireForm(t, "AvailableCommandInput", acp.AvailableCommandInput{Other: json.RawMessage(choice)}, choice)
	unencodable(t, acp.AvailableCommandInput{}, acp.AvailableCommand{Name: "x", Description: "X", Input: &acp.AvailableCommandInput{}})
	refused[acp.AvailableCommand](t, `"clear"`, `{"name":7}`, `{"name":"x","description":"X","input":"text"}`, `{"name":"x","description":"X","input":{"type":"text","hint":7}}`)
}

func TestPermissionRequestsOnTheWire(t *testing.T) {
	options := []acp.PermissionOption{
		{OptionId: "once", Name: "Allow", Kind: acp.PermissionOptionKindAllowOnce},
		{OptionId: "always", Name: "Always allow", Kind: acp.PermissionOptionKindAllowAlways},
		{OptionId: "no", Name: "Reject", Kind: acp.PermissionOptionKindRejectOnce},
		{OptionId: "never", Name: "Never allow", Kind: acp.PermissionOptionKindRejectAlways, Meta: wireMeta},
	}
	const optionsJSON = `"options":[{"optionId":"once","name":"Allow","kind":"allow_once"},{"optionId":"always","name":"Always allow","kind":"allow_always"},
		{"optionId":"no","name":"Reject","kind":"reject_once"},{"optionId":"never","name":"Never allow","kind":"reject_always",` + wireMetaJSON + `}]`

	call := acp.ToolCallUpdate{ToolCallId: "call-1", Title: acp.PatchSet("Write a.txt"), Kind: acp.PatchSet(acp.ToolKindEdit), Status: acp.PatchSet(acp.ToolCallStatusPending),
		Content: acp.PatchSet([]acp.ToolCallContent{{Diff: &acp.ToolCallContentDiff{Changes: []acp.DiffChange{{Operation: acp.DiffOperationAdd, Path: "/work/a.txt"}}}}}), RawInput: acp.PatchSet(json.RawMessage(`{"path":"a.txt"}`))}
	request := wireForm(t, "RequestPermissionRequest", acp.RequestPermissionRequest{SessionId: "s1", Title: "Write a.txt", Description: new("The agent wants to write a file."), Subject: acp.ToolCallSubject(call), Options: options, Meta: wireMeta},
		`{"sessionId":"s1","title":"Write a.txt","description":"The agent wants to write a file.",
		"subject":{"type":"tool_call","toolCall":{"toolCallId":"call-1","title":"Write a.txt","kind":"edit","status":"pending","content":[{"type":"diff","changes":[{"operation":"add","path":"/work/a.txt"}]}],"rawInput":{"path":"a.txt"}}},`+
			optionsJSON+`,`+wireMetaJSON+`}`)
	subject := request.Subject.ToolCall
	if subject == nil || request.Subject.Command != nil || subject.ToolCall.ToolCallId != "call-1" || *subject.ToolCall.Kind.Ptr() != acp.ToolKindEdit || !subject.ToolCall.Name.IsUnset() {
		t.Fatalf("subject = %+v", request.Subject)
	}
	if len(request.Options) != 4 || request.Options[3].Kind != acp.PermissionOptionKindRejectAlways || *request.Description != "The agent wants to write a file." {
		t.Fatalf("request = %+v", request)
	}

	command := wireForm(t, "RequestPermissionRequest", acp.RequestPermissionRequest{SessionId: "s1", Title: "Run a command", Options: options[:1],
		Subject: &acp.RequestPermissionSubject{Command: &acp.CommandPermissionSubject{Command: "rm -rf build", Cwd: "/work", ToolCallId: new(acp.ToolCallId("call-1")), TerminalId: new(acp.TerminalId("term-1")), Meta: wireMeta}}},
		`{"sessionId":"s1","title":"Run a command","subject":{"type":"command","command":"rm -rf build","cwd":"/work","toolCallId":"call-1","terminalId":"term-1",`+wireMetaJSON+`},
		"options":[{"optionId":"once","name":"Allow","kind":"allow_once"}]}`)
	if subject := command.Subject.Command; subject == nil || subject.Command != "rm -rf build" || subject.Cwd != "/work" || *subject.ToolCallId != "call-1" || *subject.TerminalId != "term-1" {
		t.Fatalf("subject = %+v", command.Subject)
	}
	wireForm(t, "RequestPermissionSubject", acp.RequestPermissionSubject{Command: &acp.CommandPermissionSubject{Command: "ls", Cwd: "/work"}}, `{"type":"command","command":"ls","cwd":"/work"}`)
	wireForm(t, "RequestPermissionSubject", *acp.ToolCallSubject(acp.ToolCallUpdate{ToolCallId: "call-1"}), `{"type":"tool_call","toolCall":{"toolCallId":"call-1"}}`)
	wireForm(t, "RequestPermissionSubject", acp.RequestPermissionSubject{ToolCall: &acp.ToolCallPermissionSubject{ToolCall: acp.ToolCallUpdate{ToolCallId: "call-1"}, Meta: wireMeta}}, `{"type":"tool_call","toolCall":{"toolCallId":"call-1"},`+wireMetaJSON+`}`)
	const network = `{"type":"_example.org/network","host":"example.org"}`
	if other := wireForm(t, "RequestPermissionSubject", acp.RequestPermissionSubject{Other: json.RawMessage(network)}, network); other.ToolCall != nil || string(other.Other) != network {
		t.Fatalf("unknown subject = %+v", other)
	}
	// A question about nothing in particular has no subject.
	if plain := wireForm(t, "RequestPermissionRequest", acp.RequestPermissionRequest{SessionId: "s1", Title: "Continue?", Options: options[:1]},
		`{"sessionId":"s1","title":"Continue?","options":[{"optionId":"once","name":"Allow","kind":"allow_once"}]}`); plain.Subject != nil || plain.Description != nil {
		t.Fatalf("request = %+v", plain)
	}

	selected := wireForm(t, "RequestPermissionResponse", acp.RequestPermissionResponse{Outcome: acp.NewRequestPermissionOutcomeSelected("once"), Meta: wireMeta}, `{"outcome":{"outcome":"selected","optionId":"once"},`+wireMetaJSON+`}`)
	if selected.Outcome.Selected == nil || selected.Outcome.Cancelled != nil || selected.Outcome.Selected.OptionId != "once" {
		t.Fatalf("outcome = %+v", selected.Outcome)
	}
	cancelled := wireForm(t, "RequestPermissionResponse", acp.RequestPermissionResponse{Outcome: acp.NewRequestPermissionOutcomeCancelled()}, `{"outcome":{"outcome":"cancelled"}}`)
	if cancelled.Outcome.Cancelled == nil || cancelled.Outcome.Selected != nil {
		t.Fatalf("outcome = %+v", cancelled.Outcome)
	}
	wireForm(t, "RequestPermissionOutcome", acp.RequestPermissionOutcome{Selected: &acp.RequestPermissionOutcomeSelected{OptionId: "no", Meta: wireMeta}}, `{"outcome":"selected","optionId":"no",`+wireMetaJSON+`}`)
	wireForm(t, "RequestPermissionOutcome", acp.RequestPermissionOutcome{Cancelled: &acp.RequestPermissionOutcomeCancelled{Meta: wireMeta}}, `{"outcome":"cancelled",`+wireMetaJSON+`}`)
	const deferred = `{"outcome":"_example.org/deferred","until":"tomorrow"}`
	if other := wireForm(t, "RequestPermissionOutcome", acp.RequestPermissionOutcome{Other: json.RawMessage(deferred)}, deferred); other.Selected != nil || other.Cancelled != nil || string(other.Other) != deferred {
		t.Fatalf("unknown outcome = %+v", other)
	}
	unencodable(t, acp.RequestPermissionOutcome{}, acp.RequestPermissionResponse{}, acp.RequestPermissionSubject{})
	refused[acp.RequestPermissionRequest](t, `{"sessionId":"s1","title":"t","options":{}}`, `{"sessionId":"s1","title":"t","options":[],"subject":"tool"}`, `{"sessionId":"s1","title":"t","options":[],"subject":{"type":"tool_call","toolCall":"call-1"}}`)
	refused[acp.RequestPermissionResponse](t, `{"outcome":"selected"}`, `{"outcome":{"outcome":7}}`, `{"outcome":{"outcome":"selected","optionId":7}}`)
}

func TestElicitationsOnTheWire(t *testing.T) {
	const date = `{"type":"_example.org/date","title":"When"}`
	form := wireForm(t, "CreateElicitationRequest", acp.CreateElicitationRequest{Form: &acp.CreateElicitationForm{
		Message: "Who are you?",
		Session: &acp.ElicitationSessionScope{SessionId: "s1", ToolCallId: new(acp.ToolCallId("call-1"))},
		RequestedSchema: acp.ElicitationSchema{
			Title: new("Profile"), Description: new("About you"), Required: []string{"name", "age"}, Meta: wireMeta,
			Properties: map[string]acp.ElicitationPropertySchema{
				"name":  {String: &acp.ElicitationPropertySchemaString{Title: new("Name"), Description: new("Your name"), MinLength: new(int64(1)), MaxLength: new(int64(40)), Default: new("Ada"), Meta: wireMeta}},
				"email": {String: &acp.ElicitationPropertySchemaString{Format: new(acp.StringFormatEmail)}},
				"color": {String: &acp.ElicitationPropertySchemaString{Enum: []string{"red", "green"}, Default: new("red")}},
				"size":  {String: &acp.ElicitationPropertySchemaString{OneOf: []acp.EnumOption{{Const: "s", Title: "Small"}, {Const: "l", Title: "Large", Description: new("Roomy"), Meta: wireMeta}}}},
				"score": {Number: &acp.ElicitationPropertySchemaNumber{Title: new("Score"), Description: new("Between 0 and 1"), Minimum: new(0.0), Maximum: new(1.0), Default: new(0.5), Meta: wireMeta}},
				"age":   {Integer: &acp.ElicitationPropertySchemaInteger{Title: new("Age"), Description: new("In years"), Minimum: new(int64(0)), Maximum: new(int64(150)), Default: new(int64(36)), Meta: wireMeta}},
				"admin": {Boolean: &acp.ElicitationPropertySchemaBoolean{Title: new("Admin"), Description: new("May change settings"), Default: new(false), Meta: wireMeta}},
				"tags": {Array: &acp.ElicitationPropertySchemaArray{Title: new("Tags"), Description: new("Pick some"), MinItems: new(int64(1)), MaxItems: new(int64(2)),
					Items: acp.MultiSelectItems{String: &acp.StringMultiSelectItems{Enum: []string{"a", "b", "c"}, Meta: wireMeta}}, Default: []string{"a"}, Meta: wireMeta}},
				"teams": {Array: &acp.ElicitationPropertySchemaArray{Items: acp.MultiSelectItems{Titled: &acp.TitledMultiSelectItems{AnyOf: []acp.EnumOption{{Const: "core", Title: "Core"}, {Const: "web", Title: "Web"}}, Meta: wireMeta}}}},
				"when":  {Other: json.RawMessage(date)},
			},
		},
		Meta: wireMeta,
	}}, `{"mode":"form","message":"Who are you?","sessionId":"s1","toolCallId":"call-1","requestedSchema":{"type":"object","title":"Profile","description":"About you","required":["name","age"],`+wireMetaJSON+`,
		"properties":{
			"name":{"type":"string","title":"Name","description":"Your name","minLength":1,"maxLength":40,"default":"Ada",`+wireMetaJSON+`},
			"email":{"type":"string","format":"email"},
			"color":{"type":"string","enum":["red","green"],"default":"red"},
			"size":{"type":"string","oneOf":[{"const":"s","title":"Small"},{"const":"l","title":"Large","description":"Roomy",`+wireMetaJSON+`}]},
			"score":{"type":"number","title":"Score","description":"Between 0 and 1","minimum":0,"maximum":1,"default":0.5,`+wireMetaJSON+`},
			"age":{"type":"integer","title":"Age","description":"In years","minimum":0,"maximum":150,"default":36,`+wireMetaJSON+`},
			"admin":{"type":"boolean","title":"Admin","description":"May change settings","default":false,`+wireMetaJSON+`},
			"tags":{"type":"array","title":"Tags","description":"Pick some","minItems":1,"maxItems":2,"items":{"type":"string","enum":["a","b","c"],`+wireMetaJSON+`},"default":["a"],`+wireMetaJSON+`},
			"teams":{"type":"array","items":{"anyOf":[{"const":"core","title":"Core"},{"const":"web","title":"Web"}],`+wireMetaJSON+`}},
			"when":`+date+`}},`+wireMetaJSON+`}`)
	if form.Form == nil || form.Url != nil || form.SessionId() != "s1" || *form.Form.Session.ToolCallId != "call-1" || form.Form.Request != nil {
		t.Fatalf("form = %+v", form.Form)
	}
	properties := form.Form.RequestedSchema.Properties
	if len(properties) != 10 || *properties["name"].String.MinLength != 1 || *properties["email"].String.Format != acp.StringFormatEmail || properties["size"].String.OneOf[1].Const != "l" ||
		*properties["score"].Number.Maximum != 1 || *properties["age"].Integer.Default != 36 || *properties["admin"].Boolean.Default ||
		!slices.Equal(properties["tags"].Array.Items.String.Enum, []string{"a", "b", "c"}) || properties["teams"].Array.Items.Titled.AnyOf[1].Title != "Web" || string(properties["when"].Other) != date {
		t.Fatalf("properties = %+v", properties)
	}
	for _, format := range []acp.StringFormat{acp.StringFormatEmail, acp.StringFormatUri, acp.StringFormatDate, acp.StringFormatDateTime} {
		wireForm(t, "ElicitationPropertySchema", acp.ElicitationPropertySchema{String: &acp.ElicitationPropertySchemaString{Format: &format}}, `{"type":"string","format":"`+string(format)+`"}`)
	}
	wireForm(t, "ElicitationPropertySchema", acp.ElicitationPropertySchema{String: &acp.ElicitationPropertySchemaString{}}, `{"type":"string"}`)
	wireForm(t, "ElicitationPropertySchema", acp.ElicitationPropertySchema{Number: &acp.ElicitationPropertySchemaNumber{}}, `{"type":"number"}`)
	wireForm(t, "ElicitationPropertySchema", acp.ElicitationPropertySchema{Integer: &acp.ElicitationPropertySchemaInteger{}}, `{"type":"integer"}`)
	wireForm(t, "ElicitationPropertySchema", acp.ElicitationPropertySchema{Boolean: &acp.ElicitationPropertySchemaBoolean{}}, `{"type":"boolean"}`)
	const items = `{"type":"_example.org/number","minimum":1}`
	if other := wireForm(t, "MultiSelectItems", acp.MultiSelectItems{Other: json.RawMessage(items)}, items); other.String != nil || other.Titled != nil {
		t.Fatalf("unknown items = %+v", other)
	}

	// A form without fields is still an object with properties.
	empty := wireForm(t, "CreateElicitationRequest", acp.CreateElicitationRequest{Form: &acp.CreateElicitationForm{Message: "Continue?", Session: &acp.ElicitationSessionScope{SessionId: "s1"}}},
		`{"mode":"form","message":"Continue?","sessionId":"s1","requestedSchema":{"type":"object","properties":{}}}`)
	if schema := empty.Form.RequestedSchema; schema.Type != acp.ElicitationSchemaTypeObject || len(schema.Properties) != 0 || empty.Form.Session.ToolCallId != nil {
		t.Fatalf("empty form = %+v", empty.Form)
	}
	wireForm(t, "ElicitationSchema", acp.ElicitationSchema{}, `{"type":"object","properties":{}}`)

	// An elicitation belongs to a session or to a request of the client,
	// whose ID travels as the client wrote it.
	for _, id := range []string{`7`, `"login-1"`, `9007199254740991`, `"9007199254740993"`} {
		scoped := wireForm(t, "CreateElicitationRequest", acp.CreateElicitationRequest{Form: &acp.CreateElicitationForm{Message: "Token?", Request: &acp.ElicitationRequestScope{RequestId: json.RawMessage(id)}}},
			`{"mode":"form","message":"Token?","requestId":`+id+`,"requestedSchema":{"type":"object","properties":{}}}`)
		if scoped.SessionId() != "" || scoped.Form.Session != nil || string(scoped.Form.Request.RequestId) != id {
			t.Fatalf("form of request %s = %+v", id, scoped.Form)
		}
	}
	link := wireForm(t, "CreateElicitationRequest", acp.CreateElicitationRequest{Url: &acp.CreateElicitationUrl{Message: "Log in", ElicitationId: "e1", Url: "https://example.org/login", Session: &acp.ElicitationSessionScope{SessionId: "s1"}, Meta: wireMeta}},
		`{"mode":"url","message":"Log in","elicitationId":"e1","url":"https://example.org/login","sessionId":"s1",`+wireMetaJSON+`}`)
	if link.Url == nil || link.Form != nil || link.SessionId() != "s1" || link.Url.ElicitationId != "e1" || link.Url.Url != "https://example.org/login" {
		t.Fatalf("url = %+v", link.Url)
	}
	link = wireForm(t, "CreateElicitationRequest", acp.CreateElicitationRequest{Url: &acp.CreateElicitationUrl{Message: "Log in", ElicitationId: "e1", Url: "https://example.org/login", Request: &acp.ElicitationRequestScope{RequestId: json.RawMessage(`"login-1"`)}}},
		`{"mode":"url","message":"Log in","elicitationId":"e1","url":"https://example.org/login","requestId":"login-1"}`)
	if link.SessionId() != "" || string(link.Url.Request.RequestId) != `"login-1"` {
		t.Fatalf("url = %+v", link.Url)
	}
	const spoken = `{"mode":"_example.org/voice","message":"Say it","sessionId":"s1","language":"en"}`
	if other := wireForm(t, "CreateElicitationRequest", acp.CreateElicitationRequest{Other: json.RawMessage(spoken)}, spoken); other.Form != nil || other.Url != nil || other.SessionId() != "" {
		t.Fatalf("unknown elicitation = %+v", other)
	}
	session, request := &acp.ElicitationSessionScope{SessionId: "s1"}, &acp.ElicitationRequestScope{RequestId: json.RawMessage(`7`)}
	unencodable(t, acp.CreateElicitationRequest{},
		acp.CreateElicitationRequest{Form: &acp.CreateElicitationForm{Message: "m"}},
		acp.CreateElicitationRequest{Form: &acp.CreateElicitationForm{Message: "m", Session: session, Request: request}},
		acp.CreateElicitationRequest{Url: &acp.CreateElicitationUrl{Message: "m", ElicitationId: "e", Url: "https://example.org"}},
		acp.CreateElicitationRequest{Url: &acp.CreateElicitationUrl{Message: "m", ElicitationId: "e", Url: "https://example.org", Session: session, Request: request}},
		acp.ElicitationPropertySchema{}, acp.MultiSelectItems{})
	refused[acp.CreateElicitationRequest](t, `"form"`, `{"mode":7}`, `{"mode":"form","message":"m","sessionId":7,"requestedSchema":{"type":"object","properties":{}}}`,
		`{"mode":"form","message":"m","sessionId":"s","requestedSchema":{"type":"object","properties":{"a":{"type":"string","minLength":"1"}}}}`, `{"mode":"url","message":"m","sessionId":"s","url":7}`)

	// The answer holds one value for each field the user filled in.
	accepted := wireForm(t, "CreateElicitationResponse", acp.CreateElicitationResponse{Accept: &acp.CreateElicitationAccept{Content: map[string]acp.ElicitationContentValue{
		"name": acp.NewElicitationContentValueString("Ada"), "motto": acp.NewElicitationContentValueString(""), "age": acp.NewElicitationContentValueInteger(36), "debt": acp.NewElicitationContentValueInteger(-9007199254740993),
		"score": acp.NewElicitationContentValueNumber(0.5), "admin": acp.NewElicitationContentValueBoolean(false), "tags": acp.NewElicitationContentValueStringArray("a", "b"), "teams": acp.NewElicitationContentValueStringArray(),
	}, Meta: wireMeta}}, `{"action":"accept","content":{"name":"Ada","motto":"","age":36,"debt":-9007199254740993,"score":0.5,"admin":false,"tags":["a","b"],"teams":[]},`+wireMetaJSON+`}`)
	content := accepted.Accept.Content
	if accepted.Decline != nil || accepted.Cancel != nil || len(content) != 8 || *content["name"].String != "Ada" || *content["motto"].String != "" || *content["age"].Integer != 36 || *content["debt"].Integer != -9007199254740993 ||
		*content["score"].Number != 0.5 || bool(*content["admin"].Boolean) || !slices.Equal(*content["tags"].StringArray, []string{"a", "b"}) || content["teams"].StringArray == nil || len(*content["teams"].StringArray) != 0 {
		t.Fatalf("content = %+v", content)
	}
	if content["age"].Number != nil || content["score"].Integer != nil || content["name"].Boolean != nil {
		t.Fatalf("content = %+v", content)
	}
	// A number without a fraction reads as an integer: JSON does not tell
	// the two apart.
	whole := wireForm(t, "CreateElicitationResponse", acp.CreateElicitationResponse{Accept: &acp.CreateElicitationAccept{Content: map[string]acp.ElicitationContentValue{"n": acp.NewElicitationContentValueNumber(2)}}},
		`{"action":"accept","content":{"n":2}}`)
	if value := whole.Accept.Content["n"]; value.Integer == nil || *value.Integer != 2 || value.Number != nil {
		t.Fatalf("whole number = %+v", value)
	}
	if blank := wireForm(t, "CreateElicitationResponse", acp.CreateElicitationResponse{Accept: &acp.CreateElicitationAccept{}}, `{"action":"accept"}`); blank.Accept == nil || blank.Accept.Content != nil {
		t.Fatalf("accept without content = %+v", blank)
	}
	if declined := wireForm(t, "CreateElicitationResponse", acp.CreateElicitationResponse{Decline: &acp.CreateElicitationDecline{}}, `{"action":"decline"}`); declined.Decline == nil || declined.Accept != nil {
		t.Fatalf("decline = %+v", declined)
	}
	wireForm(t, "CreateElicitationResponse", acp.CreateElicitationResponse{Decline: &acp.CreateElicitationDecline{Meta: wireMeta}}, `{"action":"decline",`+wireMetaJSON+`}`)
	if cancelled := wireForm(t, "CreateElicitationResponse", acp.CreateElicitationResponse{Cancel: &acp.CreateElicitationCancel{}}, `{"action":"cancel"}`); cancelled.Cancel == nil || cancelled.Decline != nil {
		t.Fatalf("cancel = %+v", cancelled)
	}
	wireForm(t, "CreateElicitationResponse", acp.CreateElicitationResponse{Cancel: &acp.CreateElicitationCancel{Meta: wireMeta}}, `{"action":"cancel",`+wireMetaJSON+`}`)
	const later = `{"action":"_example.org/later","until":"tomorrow"}`
	if other := wireForm(t, "CreateElicitationResponse", acp.CreateElicitationResponse{Other: json.RawMessage(later)}, later); other.Accept != nil || string(other.Other) != later {
		t.Fatalf("unknown answer = %+v", other)
	}
	unencodable(t, acp.CreateElicitationResponse{}, acp.ElicitationContentValue{})
	refused[acp.CreateElicitationResponse](t, `"accept"`, `{"action":7}`, `{"action":"accept","content":[]}`)

	wireForm(t, "CompleteElicitationNotification", acp.CompleteElicitationNotification{ElicitationId: "e1", Meta: wireMeta}, `{"elicitationId":"e1",`+wireMetaJSON+`}`)
}

func TestErrorsOnTheWire(t *testing.T) {
	missing := wireForm(t, "Error", acp.SessionNotFound("s1"), `{"code":-32002,"message":"Resource not found","data":{"sessionId":"s1"}}`)
	var data acp.SessionNotFoundErrorData
	if err := json.Unmarshal(missing.Data, &data); err != nil || missing.Code != acp.CodeResourceNotFound || data.SessionId != "s1" {
		t.Fatalf("error = %+v, %v", missing, err)
	}
	// The error reads as its wire form.
	if text := missing.Error(); !sameJSON(t, []byte(text), []byte(`{"code":-32002,"message":"Resource not found","data":{"sessionId":"s1"}}`)) {
		t.Fatalf("error text = %s", text)
	}
	wireForm(t, "Error", acp.NewMethodNotFound("session/steer"), `{"code":-32601,"message":"Method not found","data":{"method":"session/steer"}}`)
	wireForm(t, "Error", acp.NewInvalidParams("cwd must be absolute"), `{"code":-32602,"message":"Invalid params","data":"cwd must be absolute"}`)
	wireForm(t, "Error", acp.NewInternalError(map[string]any{"reason": "backend"}), `{"code":-32603,"message":"Internal error","data":{"reason":"backend"}}`)
	wireForm(t, "Error", acp.NewAuthRequired(nil), `{"code":-32000,"message":"Authentication required"}`)
	wireForm(t, "Error", acp.NewRequestError(acp.CodeRequestCancelled, "Request cancelled", nil), `{"code":-32800,"message":"Request cancelled"}`)
	wireForm(t, "Error", acp.NewRequestError(acp.CodeUnsupportedProtocolVersion, "Unsupported protocol version", acp.UnsupportedProtocolVersionErrorData{Requested: 3, Supported: []acp.ProtocolVersion{2}}),
		`{"code":-32022,"message":"Unsupported protocol version","data":{"requested":3,"supported":[2]}}`)
	// Data is kept as it was read.
	exact := wireForm(t, "Error", &acp.RequestError{Code: 4711, Message: "quota", Data: json.RawMessage(`{"left":9007199254740993}`)}, `{"code":4711,"message":"quota","data":{"left":9007199254740993}}`)
	if string(exact.Data) != `{"left":9007199254740993}` {
		t.Fatalf("error data = %s", exact.Data)
	}
	// Data that cannot be encoded is left out.
	if unsendable := acp.NewRequestError(1, "m", make(chan int)); unsendable.Data != nil {
		t.Fatalf("error data = %s", unsendable.Data)
	}
	if text := (*acp.RequestError)(nil).Error(); text != "<nil>" {
		t.Fatalf("text of no error = %q", text)
	}
}

func TestPatchOnTheWire(t *testing.T) {
	type record struct {
		Name  acp.Patch[string]          `json:"name,omitzero"`
		Count acp.Patch[int64]           `json:"count,omitzero"`
		Tags  acp.Patch[[]string]        `json:"tags,omitzero"`
		Meta  acp.Patch[acp.Meta]        `json:"meta,omitzero"`
		Raw   acp.Patch[json.RawMessage] `json:"raw,omitzero"`
	}
	encode := func(r record) string {
		t.Helper()
		data, err := json.Marshal(r)
		if err != nil {
			t.Fatal(err)
		}
		return string(data)
	}
	// A member is absent, null or a value. An empty value is a value.
	if got := encode(record{}); got != `{}` {
		t.Fatalf("unset = %s", got)
	}
	if got := encode(record{Name: acp.PatchNull[string](), Count: acp.PatchNull[int64](), Tags: acp.PatchNull[[]string](), Meta: acp.PatchNull[acp.Meta](), Raw: acp.PatchNull[json.RawMessage]()}); got != `{"name":null,"count":null,"tags":null,"meta":null,"raw":null}` {
		t.Fatalf("null = %s", got)
	}
	if got := encode(record{Name: acp.PatchSet(""), Count: acp.PatchSet(int64(0)), Tags: acp.PatchSet([]string(nil)), Meta: acp.PatchSet(acp.Meta(nil)), Raw: acp.PatchSet(json.RawMessage(`{"a":[1]}`))}); got != `{"name":"","count":0,"tags":[],"meta":{},"raw":{"a":[1]}}` {
		t.Fatalf("empty values = %s", got)
	}
	if got := encode(record{Name: acp.PatchSet("n"), Count: acp.PatchSet(int64(7)), Tags: acp.PatchSet([]string{"a"}), Meta: acp.PatchSet(acp.Meta{"k": "v"})}); got != `{"name":"n","count":7,"tags":["a"],"meta":{"k":"v"}}` {
		t.Fatalf("values = %s", got)
	}
	// JSON that is not there cannot be a value.
	if got := encode(record{Raw: acp.PatchSet(json.RawMessage(nil))}); got != `{"raw":null}` {
		t.Fatalf("missing JSON = %s", got)
	}

	var read record
	if err := json.Unmarshal([]byte(`{"name":"n","count":null,"tags":[],"raw":{"n":9007199254740993}}`), &read); err != nil {
		t.Fatal(err)
	}
	if name, ok := read.Name.Value(); !ok || name != "n" || read.Name.IsNull() || read.Name.IsUnset() || *read.Name.Ptr() != "n" {
		t.Fatalf("name = %+v", read.Name)
	}
	if count, ok := read.Count.Value(); ok || count != 0 || !read.Count.IsNull() || read.Count.IsUnset() || read.Count.Ptr() != nil {
		t.Fatalf("count = %+v", read.Count)
	}
	if tags, ok := read.Tags.Value(); !ok || tags == nil || len(tags) != 0 {
		t.Fatalf("tags = %+v", read.Tags)
	}
	if _, ok := read.Meta.Value(); ok || !read.Meta.IsUnset() || read.Meta.IsNull() || read.Meta.Ptr() != nil || !read.Meta.IsZero() || read.Count.IsZero() {
		t.Fatalf("meta = %+v", read.Meta)
	}
	if raw, _ := read.Raw.Value(); string(raw) != `{"n":9007199254740993}` {
		t.Fatalf("raw = %s", raw)
	}
	if got := encode(read); got != `{"name":"n","count":null,"tags":[],"raw":{"n":9007199254740993}}` {
		t.Fatalf("read and written = %s", got)
	}
	refused[record](t, `{"name":7}`, `{"count":"7"}`, `{"tags":"a"}`, `{"meta":[]}`)

	// The pointer is a copy: changing it does not change the patch.
	name := acp.PatchSet("n")
	*name.Ptr() = "changed"
	if value, _ := name.Value(); value != "n" {
		t.Fatalf("patch changed through its pointer: %q", value)
	}
	if !acp.PatchFromPtr[string](nil).IsUnset() {
		t.Fatal("a patch from no pointer is set")
	}
	if value, ok := acp.PatchFromPtr(new("n")).Value(); !ok || value != "n" {
		t.Fatalf("patch from a pointer = %q, %v", value, ok)
	}
}
