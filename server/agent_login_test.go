package server

import (
	"context"
	"errors"
	"iter"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/adrianliechti/wingman-agent/pkg/code"
	"github.com/adrianliechti/wingman-agent/pkg/harness"
	types "github.com/microsoft/agent-host-protocol/clients/go/ahptypes"
)

type loginProtocolAgent struct {
	*protocolAgent
	failure error
	logins  []string
}

func (a *loginProtocolAgent) Send(ctx context.Context, id string, input []harness.Content) (iter.Seq2[harness.Message, error], error) {
	stream, err := a.protocolAgent.Send(ctx, id, input)
	return func(yield func(harness.Message, error) bool) {
		for message, err := range stream {
			if !yield(message, err) {
				return
			}
		}
		yield(harness.Message{}, a.failure)
	}, err
}

func (a *loginProtocolAgent) Login(_ context.Context, method string) error {
	if method != "chatgpt" {
		return errors.New("unknown login method")
	}
	a.logins = append(a.logins, method)
	return nil
}

func (a *loginProtocolAgent) MissingLogin(context.Context) ([]code.LoginMethod, error) {
	if len(a.logins) > 0 {
		return nil, nil
	}
	return []code.LoginMethod{{ID: "chatgpt", Name: "ChatGPT"}}, nil
}

// A turn refused for want of a login tells clients which logins there are;
// the next failure does not.
func TestATurnRefusedForALoginOffersIt(t *testing.T) {
	t.Setenv("WINGMAN_HOME", t.TempDir())
	s, _, base := newProtocolServer(t)
	agent := &loginProtocolAgent{protocolAgent: base, failure: &code.LoginError{Message: "Codex needs you to log in", Methods: []code.LoginMethod{{ID: "chatgpt", Name: "ChatGPT"}}}}
	b := s.Project.bindBackend("codex", agent)
	s.Project.backendsMu.Lock()
	s.Project.backends[b.id] = &backendEntry{runtime: b}
	s.Project.backendsMu.Unlock()
	c := b.session("saved")
	c.load()
	ch, err := s.Project.attachSession(c, s.Project.canonicalURI("codex", "saved"), "Test", time.Now())
	if err != nil {
		t.Fatal(err)
	}
	fail := func(id string) types.ErrorInfo {
		t.Helper()
		if record := c.command(t.Context(), Command{ID: id, Type: "send", Text: id}); record.err != nil {
			t.Fatal(record.err)
		}
		for deadline := time.Now().Add(5 * time.Second); time.Now().Before(deadline); time.Sleep(5 * time.Millisecond) {
			s.Project.host.mu.Lock()
			turns := ch.chat.Turns
			s.Project.host.mu.Unlock()
			if len(turns) == 0 || turns[len(turns)-1].Id != id {
				continue
			}
			for _, part := range turns[len(turns)-1].ResponseParts {
				if failed, ok := part.Value.(*types.ErrorResponsePart); ok {
					return failed.Error
				}
			}
		}
		t.Fatalf("turn %s did not fail", id)
		return types.ErrorInfo{}
	}
	if info := fail("first"); info.ErrorType != errorTypeLogin || string(info.Meta[loginMeta]) != `[{"id":"chatgpt","name":"ChatGPT"}]` {
		t.Fatalf("refused turn = %+v", info)
	}
	agent.failure = errors.New("overloaded")
	if info := fail("second"); info.ErrorType != "agent" || info.Meta != nil {
		t.Fatalf("later failure = %+v", info)
	}

	missing := func(agent, want string) {
		t.Helper()
		response := httptest.NewRecorder()
		s.missingLogin(response, httptest.NewRequest(http.MethodGet, "/?agent="+agent, nil))
		if response.Code != http.StatusOK || strings.TrimSpace(response.Body.String()) != want {
			t.Errorf("missing login of %s = %d %s", agent, response.Code, response.Body)
		}
	}
	missing("codex", `[{"id":"chatgpt","name":"ChatGPT"}]`)
	missing("one", `[]`)
	missing("not-running", `[]`)

	login := jsonAction(s.loginAgent)
	for body, status := range map[string]int{
		`{"agent":"codex","method":"chatgpt"}`:   http.StatusOK,
		`{"agent":"codex","method":"other"}`:     http.StatusConflict,
		`{"agent":"one","method":"chatgpt"}`:     http.StatusConflict,
		`{"agent":"missing","method":"chatgpt"}`: http.StatusConflict,
	} {
		response := httptest.NewRecorder()
		login(response, httptest.NewRequest(http.MethodPost, "/", strings.NewReader(body)))
		if response.Code != status {
			t.Errorf("%s = %d %s", body, response.Code, response.Body)
		}
	}
	missing("codex", `[]`)
	if len(agent.logins) != 1 {
		t.Fatalf("logins = %v", agent.logins)
	}
}
