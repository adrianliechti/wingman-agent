// Package agy bridges Antigravity's ACP v1 server, `agy acp`, to ACP v2.
package agy

import (
	"context"
	"errors"
	"io"
	"sync"
	"time"

	"github.com/adrianliechti/wingman-agent/pkg/acp"
	"github.com/adrianliechti/wingman-agent/pkg/acp/v1"
)

const (
	loginGoogle  acp.AuthMethodId = "oauth-personal"
	loginTimeout                  = 10 * time.Minute
)

type Options struct {
	Path string
	// Args are passed to Path and name the acp subcommand: `acp` by default.
	// Others point Antigravity at a gateway, which needs no login.
	Args []string
	Dir  string
	Env  []string

	Stderr io.Writer
}

type Agent struct {
	*v1.Agent
	native  bool
	loginMu sync.Mutex
}

var _ acp.AuthStatusProvider = (*Agent)(nil)

func New(opts Options) *Agent {
	if opts.Path == "" {
		opts.Path = "agy"
	}
	native := len(opts.Args) == 0
	if native {
		opts.Args = []string{"acp"}
	}
	return &Agent{native: native, Agent: v1.New(v1.Options{
		Name: "antigravity", Path: opts.Path, Args: opts.Args, Dir: opts.Dir, Env: opts.Env, Stderr: opts.Stderr,
		AssumeCapabilities: true,
	})}
}

func (a *Agent) Initialize(ctx context.Context, params acp.InitializeRequest) (acp.InitializeResponse, error) {
	resp, err := a.Agent.Initialize(ctx, params)
	if err != nil {
		return resp, err
	}
	resp.Info.Title = new("Antigravity")
	// The other logins need a key or a cloud project, for which no client asks.
	offered := resp.AuthMethods
	resp.AuthMethods = nil
	for _, method := range offered {
		if a.native && method.ID() == loginGoogle {
			resp.AuthMethods = []acp.AuthMethod{{Agent: &acp.AuthMethodAgent{
				MethodId:    loginGoogle,
				Name:        "Google",
				Description: new("Sign in to Antigravity in the browser, as `agy login` does"),
			}}}
			resp.Capabilities.Auth = &acp.AgentAuthCapabilities{Status: &acp.Capability{}}
		}
	}
	return resp, nil
}

// Login has Antigravity open its own login page and waits until the user is done.
func (a *Agent) Login(ctx context.Context, params acp.LoginRequest) (acp.LoginResponse, error) {
	if !a.native || params.MethodId != loginGoogle {
		return acp.LoginResponse{}, acp.NewInvalidParams("unknown login method")
	}
	if !a.loginMu.TryLock() {
		return acp.LoginResponse{}, errors.New("an Antigravity login is already in progress")
	}
	defer a.loginMu.Unlock()
	ctx, cancel := context.WithTimeout(ctx, loginTimeout)
	defer cancel()
	return a.Agent.Login(ctx, params)
}

// AuthStatus asks for the sessions, which Antigravity refuses without a login.
func (a *Agent) AuthStatus(ctx context.Context, _ acp.AuthStatusRequest) (acp.AuthStatusResponse, error) {
	if !a.native {
		return acp.AuthStatusResponse{State: acp.AuthStateUnknown}, nil
	}
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	_, err := a.ListSessions(ctx, acp.ListSessionsRequest{})
	return v1.AuthStatus(err, "Antigravity"), nil
}
