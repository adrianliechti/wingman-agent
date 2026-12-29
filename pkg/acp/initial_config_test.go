package acp_test

import (
	"context"
	"encoding/json"
	"slices"
	"sync/atomic"
	"testing"

	"github.com/adrianliechti/wingman-agent/pkg/acp"
)

func TestInitialOptionRequiresOneValue(t *testing.T) {
	for _, option := range []acp.InitialSessionConfigOption{
		{},
		{ConfigId: "model", ValueId: new(acp.SessionConfigValueId("one")), Boolean: new(false)},
		{ConfigId: "flag", Boolean: new(true), Other: json.RawMessage(`{"type":"other"}`)},
	} {
		if _, err := json.Marshal(option); err == nil {
			t.Fatalf("encoded ambiguous or empty config option %+v", option)
		}
	}
}

func TestBadInitialOptionsRejectEntireSetupBeforeDispatch(t *testing.T) {
	a := &versionedAgent{capabilities: acp.SessionCapabilities{Options: &acp.Capability{}}}
	var calls atomic.Int32
	a.create = func(context.Context, acp.NewSessionRequest) (acp.NewSessionResponse, error) {
		calls.Add(1)
		return acp.NewSessionResponse{SessionId: "unexpected"}, nil
	}
	peer := newV2Peer(t, a)
	peer.call(t, "initialize", map[string]any{"protocolVersion": 2, "info": map[string]string{"name": "test", "version": "1"}})
	for _, raw := range []string{
		`null`, `{}`, `[null]`, `[{"type":"id","value":"one"}]`,
		`[{"configId":"missing","value":true}]`, `[{"configId":"missing","type":"id","value":null}]`,
		`[{"configId":"missing","type":"boolean","value":"false"}]`,
		`[{"configId":"missing","type":"boolean"}]`,
		`[{"configId":"model","type":"id","value":"two"},{"configId":"missing","type":"other","value":0}]`,
		`[{"configId":"x","type":"id","value":"one"},{"configId":"x","type":"boolean","value":true}]`,
	} {
		code := peer.code(t, "session/new", map[string]any{"cwd": t.TempDir(), "configOptions": json.RawMessage(raw)})
		if code != acp.CodeInvalidParams || calls.Load() != 0 {
			t.Fatalf("%s: code %d, %d backend calls", raw, code, calls.Load())
		}
	}
}

func TestInitialOptionsReevaluateChoicesInRequestOrder(t *testing.T) {
	config := func(model string) []acp.SessionConfigOption {
		options := []acp.SessionConfigOption{acp.SelectConfigOption("model", "Model", model, acp.SessionConfigSelectOptionsUngrouped{
			{Value: "one", Name: "One"}, {Value: "two", Name: "Two"},
		})}
		if model == "two" {
			options = append(options, acp.SessionConfigOption{Boolean: &acp.SessionConfigOptionBoolean{ConfigId: "fast", Name: "Fast mode"}})
		}
		return options
	}
	selectModel := acp.InitialSessionConfigOption{ConfigId: "model", ValueId: new(acp.SessionConfigValueId("two"))}
	fast := acp.InitialSessionConfigOption{ConfigId: "fast", Boolean: new(false)}
	for _, tc := range []struct {
		initial []acp.InitialSessionConfigOption
		want    []acp.SessionConfigId
	}{
		{[]acp.InitialSessionConfigOption{selectModel, fast}, []acp.SessionConfigId{"model", "fast"}},
		{[]acp.InitialSessionConfigOption{fast, selectModel}, []acp.SessionConfigId{"model"}},
		{[]acp.InitialSessionConfigOption{{ConfigId: "unknown", Boolean: new(true)}, {ConfigId: "model", Boolean: new(true)}}, nil},
		{[]acp.InitialSessionConfigOption{{ConfigId: "model", ValueId: new(acp.SessionConfigValueId("stale"))}}, nil},
	} {
		var applied []acp.SessionConfigId
		_, err := acp.ApplyInitialConfig("s", tc.initial, config("one"), func(req acp.SetSessionConfigOptionRequest) (acp.SetSessionConfigOptionResponse, error) {
			sid, id := req.Target()
			if sid != "s" || req.Boolean != nil && req.Boolean.Value {
				t.Fatalf("unexpected setting %+v", req)
			}
			applied = append(applied, id)
			return acp.SetSessionConfigOptionResponse{ConfigOptions: config("two")}, nil
		})
		if err != nil || !slices.Equal(applied, tc.want) {
			t.Fatalf("applied %v, %v, want %v", applied, err, tc.want)
		}
	}
}
