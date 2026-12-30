package acp

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/adrianliechti/wingman-agent/pkg/acp"
	"github.com/adrianliechti/wingman-agent/pkg/code"
	"github.com/adrianliechti/wingman-agent/pkg/harness"
)

// loginAgent wants a login, as Copilot does: the user logs in outside it,
// and it takes the login up when the client asks it to log in.
type loginAgent struct {
	*adapterProtocolAgent
	loggedIn bool // the user ran `copilot login`
	taken    bool // the agent read that login
	methods  []string
	state    acp.AuthState
}

func (a *loginAgent) AuthStatus(context.Context, acp.AuthStatusRequest) (acp.AuthStatusResponse, error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	return acp.AuthStatusResponse{State: a.state}, nil
}

func (a *loginAgent) Initialize(ctx context.Context, req acp.InitializeRequest) (acp.InitializeResponse, error) {
	resp, err := a.adapterProtocolAgent.Initialize(ctx, req)
	description := "Run `copilot login` in the terminal"
	resp.AuthMethods = []acp.AuthMethod{{Agent: &acp.AuthMethodAgent{MethodId: "copilot-login", Name: "Log in with Copilot CLI", Description: &description}}}
	if a.state != "" {
		resp.Capabilities.Auth = &acp.AgentAuthCapabilities{Status: &acp.Capability{}}
	}
	resp.Info = acp.Implementation{Name: "Copilot", Version: "1"}
	return resp, err
}

func (a *loginAgent) Login(_ context.Context, req acp.LoginRequest) (acp.LoginResponse, error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.methods = append(a.methods, string(req.MethodId))
	if !a.loggedIn {
		return acp.LoginResponse{}, acp.NewAuthRequired(nil)
	}
	a.taken = true
	return acp.LoginResponse{}, nil
}

func (a *loginAgent) NewSession(ctx context.Context, req acp.NewSessionRequest) (acp.NewSessionResponse, error) {
	a.mu.Lock()
	taken := a.taken
	a.mu.Unlock()
	if !taken {
		return acp.NewSessionResponse{}, acp.NewAuthRequired(nil)
	}
	return a.adapterProtocolAgent.NewSession(ctx, req)
}

// A login the user made after the agent started counts: the agent is asked
// to take it up, and the session starts.
func TestAnAgentTakesUpALoginMadeOutsideIt(t *testing.T) {
	remote := &loginAgent{adapterProtocolAgent: &adapterProtocolAgent{}}
	a := newAdapterForTest(t, remote)
	if _, err := a.NewSession(t.Context()); err == nil || !strings.Contains(err.Error(), "Copilot needs you to log in: Run `copilot login`") {
		t.Fatalf("before the login: %v", err)
	}
	remote.mu.Lock()
	remote.loggedIn = true
	remote.mu.Unlock()
	if _, err := a.NewSession(t.Context()); err != nil {
		t.Fatalf("after the login: %v", err)
	}
	remote.mu.Lock()
	defer remote.mu.Unlock()
	if len(remote.methods) != 2 || remote.methods[1] != "copilot-login" {
		t.Fatalf("login calls: %v", remote.methods)
	}
}

// A refused prompt offers the logins the agent can carry out, and the user's
// choice reaches it.
func TestARefusedPromptOffersTheAgentsLogins(t *testing.T) {
	remote := &loginAgent{adapterProtocolAgent: &adapterProtocolAgent{}, loggedIn: true, taken: true}
	remote.promptFn = func(context.Context, acp.PromptRequest) (acp.TurnResult, error) {
		return acp.TurnResult{}, acp.NewAuthRequired(nil)
	}
	a := newAdapterForTest(t, remote)
	id, err := a.NewSession(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	stream, err := a.Send(t.Context(), id, []harness.Content{{Text: "hello"}})
	if err != nil {
		t.Fatal(err)
	}
	var refused *code.LoginError
	for _, err := range stream {
		if err != nil && !errors.As(err, &refused) {
			t.Fatal(err)
		}
	}
	if refused == nil || len(refused.Methods) != 1 || refused.Methods[0] != (code.LoginMethod{ID: "copilot-login", Name: "Log in with Copilot CLI"}) {
		t.Fatalf("refusal = %+v", refused)
	}
	if err := a.Login(t.Context(), "other"); err == nil {
		t.Fatal("a login the agent does not offer was started")
	}
	if err := a.Login(t.Context(), refused.Methods[0].ID); err != nil {
		t.Fatal(err)
	}
	remote.mu.Lock()
	defer remote.mu.Unlock()
	if len(remote.methods) != 1 {
		t.Fatalf("login calls: %v", remote.methods)
	}
}

// Only an agent that says the user is signed out has its logins offered.
func TestMissingLogin(t *testing.T) {
	for state, want := range map[acp.AuthState]int{
		"":                           0, // the agent cannot tell
		acp.AuthStateUnknown:         0,
		acp.AuthStateAuthenticated:   0,
		acp.AuthStateUnauthenticated: 1,
	} {
		a := newAdapterForTest(t, &loginAgent{adapterProtocolAgent: &adapterProtocolAgent{}, state: state})
		if methods, err := a.MissingLogin(t.Context()); err != nil || len(methods) != want {
			t.Errorf("state %q: %v, %v", state, methods, err)
		}
	}
}
