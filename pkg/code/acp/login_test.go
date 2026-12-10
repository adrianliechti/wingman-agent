package acp

import (
	"context"
	"strings"
	"testing"

	"github.com/adrianliechti/wingman-agent/pkg/acp"
)

// loginAgent wants a login, as Copilot does: the user logs in outside it,
// and it takes the login up when the client asks it to log in.
type loginAgent struct {
	*adapterProtocolAgent
	loggedIn bool // the user ran `copilot login`
	taken    bool // the agent read that login
	methods  []string
}

func (a *loginAgent) Initialize(ctx context.Context, req acp.InitializeRequest) (acp.InitializeResponse, error) {
	resp, err := a.adapterProtocolAgent.Initialize(ctx, req)
	description := "Run `copilot login` in the terminal"
	resp.AuthMethods = []acp.AuthMethod{{Agent: &acp.AuthMethodAgent{MethodId: "copilot-login", Name: "Log in with Copilot CLI", Description: &description}}}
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
