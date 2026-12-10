package acptest

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestStrictCheckRefusesWhatADefinitionDoesNotDeclare(t *testing.T) {
	decode := func(document string) any {
		t.Helper()
		var value any
		if err := json.Unmarshal([]byte(document), &value); err != nil {
			t.Fatalf("%s: %v", document, err)
		}
		return value
	}
	for _, tt := range []struct {
		name, definition, document string
		strict                     bool
	}{
		{"declared members", "UpdateSessionNotification", `{"sessionId":"s","update":{"sessionUpdate":"agent_message_chunk","messageId":"m","content":{"type":"text","text":"hi"}}}`, true},
		{"member of the value", "UpdateSessionNotification", `{"sessionId":"s","session":"s","update":{"sessionUpdate":"replay_complete"}}`, false},
		{"member of a variant", "SessionUpdate", `{"sessionUpdate":"agent_message_chunk","messageId":"m","messageID":"m","content":{"type":"text","text":"hi"}}`, false},
		{"member of a nested value", "SessionUpdate", `{"sessionUpdate":"agent_message_chunk","messageId":"m","content":{"type":"text","text":"hi","mimetype":"text/plain"}}`, false},
		{"member of an item", "SessionUpdate", `{"sessionUpdate":"tool_call_update","toolCallId":"c","locations":[{"path":"/a","lineNumber":1}]}`, false},
		{"member of a map value", "CreateElicitationRequest", `{"mode":"form","message":"m","sessionId":"s","requestedSchema":{"type":"object","properties":{"name":{"type":"string","pattern":"a+"}}}}`, false},
		{"member of another variant", "SessionUpdate", `{"sessionUpdate":"state_update","state":"running","stopReason":"end_turn"}`, false},
		{"member of a stop reason", "SessionUpdate", `{"sessionUpdate":"state_update","state":"idle","stopReason":"end_turn","error":{"code":1,"message":"m"}}`, false},
		{"error of the error stop reason", "SessionUpdate", `{"sessionUpdate":"state_update","state":"idle","stopReason":"error","error":{"code":1,"message":"m","data":{"any":{"thing":1}}}}`, true},
		{"extension data", "SessionUpdate", `{"sessionUpdate":"tool_call_update","toolCallId":"c","rawInput":{"any":{"thing":1}},"rawOutput":[{"any":1}],"_meta":{"example.org/x":{"any":1}}}`, true},
		{"unknown variant", "SessionUpdate", `{"sessionUpdate":"_example.org/progress","done":1,"of":{"any":1}}`, true},
		{"unknown nested variant", "SessionUpdate", `{"sessionUpdate":"agent_message_chunk","messageId":"m","content":{"type":"_example.org/chart","series":[1]}}`, true},
		{"either scope", "CreateElicitationRequest", `{"mode":"url","message":"m","elicitationId":"e","url":"https://example.org","requestId":7}`, true},
		{"answer of any form", "CreateElicitationResponse", `{"action":"accept","content":{"a":"x","b":1,"c":0.5,"d":true,"e":["x"]}}`, true},
	} {
		value := decode(tt.document)
		if err := CheckV2(tt.definition, value); err != nil {
			t.Errorf("%s: the document is not valid at all: %v", tt.name, err)
		}
		err := CheckV2Strict(tt.definition, value)
		if tt.strict && err != nil {
			t.Errorf("%s: refused: %v", tt.name, err)
		}
		if !tt.strict && err == nil {
			t.Errorf("%s: %s passed the strict check", tt.name, tt.document)
		}
	}

	// What the plain check refuses, the strict one refuses too.
	invalid := decode(`{"sessionUpdate":"agent_message_chunk","content":{"type":"text","text":"hi"}}`)
	if CheckV2("SessionUpdate", invalid) == nil || CheckV2Strict("SessionUpdate", invalid) == nil {
		t.Error("a chunk without a message passed")
	}
	for _, check := range []func(string, any) error{CheckV2, CheckV2Strict} {
		if err := check("NoSuchDefinition", map[string]any{}); err == nil || !strings.Contains(err.Error(), "no definition NoSuchDefinition") {
			t.Errorf("unknown definition: %v", err)
		}
	}
}
