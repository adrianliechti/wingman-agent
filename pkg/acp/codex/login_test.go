package codex

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/adrianliechti/wingman-agent/pkg/acp"
)

func TestLogin(t *testing.T) {
	for _, test := range []struct {
		name, completed, want string
	}{
		{"success", `{"loginId":"mine","success":true}`, ""},
		{"failure", `{"loginId":"mine","success":false,"error":"denied"}`, "denied"},
		{"abandoned", "", context.DeadlineExceeded.Error()},
	} {
		t.Run(test.name, func(t *testing.T) {
			agent, methods := scriptedAgent(t, func(s *contractAppServer, req rpcMessage) {
				switch req.Method {
				case "account/login/start":
					// Another attempt's end says nothing about this one.
					s.notify("account/login/completed", json.RawMessage(`{"loginId":"other","success":false}`))
					if test.completed != "" {
						s.notify("account/login/completed", json.RawMessage(test.completed))
					}
					s.respond(req, json.RawMessage(`{"type":"chatgpt","loginId":"mine","authUrl":"https://example.org/login"}`))
				case "account/login/cancel":
					if string(req.Params) != `{"loginId":"mine"}` {
						t.Errorf("cancel %s", req.Params)
					}
					s.respond(req, json.RawMessage(`{"status":"canceled"}`))
				default:
					s.respond(req, json.RawMessage(`{"data":[]}`))
				}
			})
			opened := ""
			agent.openURL = func(url string) error { opened = url; return nil }
			ctx, cancel := context.WithTimeout(t.Context(), time.Second)
			defer cancel()
			_, err := agent.Login(ctx, acp.LoginRequest{MethodId: chatGPTLogin})
			if test.want == "" && err != nil || test.want != "" && (err == nil || !strings.Contains(err.Error(), test.want)) {
				t.Fatalf("login = %v", err)
			}
			if opened != "https://example.org/login" {
				t.Fatalf("opened %q", opened)
			}
			if got := slices.Contains(methods(), "account/login/cancel"); got != (test.name == "abandoned") {
				t.Fatalf("cancelled = %v, calls %v", got, methods())
			}
		})
	}
}

func TestLoginGivesUpWithoutABrowser(t *testing.T) {
	agent, methods := scriptedAgent(t, func(s *contractAppServer, req rpcMessage) {
		s.respond(req, json.RawMessage(`{"loginId":"mine","authUrl":"https://example.org/login"}`))
	})
	agent.openURL = func(string) error { return errors.New("no browser") }
	if _, err := agent.Login(t.Context(), acp.LoginRequest{MethodId: chatGPTLogin}); err == nil || !strings.Contains(err.Error(), "no browser") {
		t.Fatalf("login = %v", err)
	}
	if !slices.Contains(methods(), "account/login/cancel") {
		t.Fatal("the attempt was left open")
	}
}

func TestLoginIsOfferedForOpenAIProviders(t *testing.T) {
	for config, want := range map[string]bool{
		`{}`:                          true,
		`{"model_provider":"openai"}`: true,
		`{"model_provider":"ollama"}`: false,
		`{"model_provider":"wingman","model_providers":{"wingman":{"env_key":"WINGMAN_TOKEN"}}}`: false,
		`{"model_provider":"proxy","model_providers":{"proxy":{"requires_openai_auth":true}}}`:   true,
	} {
		var values map[string]any
		if err := json.Unmarshal([]byte(config), &values); err != nil {
			t.Fatal(err)
		}
		if got := usesOpenAILogin(values); got != want {
			t.Errorf("%s: %v", config, got)
		}
	}
}
