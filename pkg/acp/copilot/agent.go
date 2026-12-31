// Package copilot bridges GitHub Copilot's ACP v1 server, `copilot --acp`, to
// ACP v2, and adds a login: the server itself only reads one made with
// `copilot login` when it starts.
package copilot

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"io"
	"os/exec"
	"sync"
	"time"

	"github.com/adrianliechti/wingman-agent/internal/process"
	"github.com/adrianliechti/wingman-agent/pkg/acp"
	"github.com/adrianliechti/wingman-agent/pkg/acp/internal/login"
	"github.com/adrianliechti/wingman-agent/pkg/acp/v1"
)

const (
	loginMethod  acp.AuthMethodId = "copilot-login"
	loginTimeout                  = 10 * time.Minute
)

type Options struct {
	Path string
	Dir  string
	Env  []string
	// ExtraArgs apply only to the ACP server, never to login.
	ExtraArgs []string

	Stderr io.Writer
}

type Agent struct {
	*v1.Agent
	opts    Options
	loginMu sync.Mutex
}

var _ acp.AuthStatusProvider = (*Agent)(nil)

func New(opts Options) *Agent {
	opts.Path = cmp.Or(opts.Path, "copilot")
	return &Agent{opts: opts, Agent: v1.New(v1.Options{
		Name: "copilot", Path: opts.Path, Args: append([]string{"--acp", "--stdio"}, opts.ExtraArgs...), Dir: opts.Dir, Env: opts.Env, Stderr: opts.Stderr,
	})}
}

func (a *Agent) Initialize(ctx context.Context, params acp.InitializeRequest) (acp.InitializeResponse, error) {
	resp, err := a.Agent.Initialize(ctx, params)
	if err != nil {
		return resp, err
	}
	for i, method := range resp.AuthMethods {
		if method.ID() == loginMethod {
			resp.AuthMethods[i] = acp.AuthMethod{Agent: &acp.AuthMethodAgent{
				MethodId:    loginMethod,
				Name:        "GitHub Copilot",
				Description: new("Sign in to Copilot in the browser, as `copilot login` does"),
			}}
			resp.Capabilities.Auth = &acp.AgentAuthCapabilities{Status: &acp.Capability{}}
		}
	}
	return resp, nil
}

// Login has the CLI open its own login page, waits until the user is done, and
// starts the server again with the login.
func (a *Agent) Login(ctx context.Context, params acp.LoginRequest) (acp.LoginResponse, error) {
	if params.MethodId != loginMethod {
		return acp.LoginResponse{}, acp.NewInvalidParams("unknown login method")
	}
	if !a.loginMu.TryLock() {
		return acp.LoginResponse{}, errors.New("a Copilot login is already in progress")
	}
	defer a.loginMu.Unlock()
	ctx, cancel := context.WithTimeout(ctx, loginTimeout)
	defer cancel()

	cmd := exec.CommandContext(ctx, a.opts.Path, "login")
	cmd.WaitDelay = 2 * time.Second
	process.Hide(cmd)
	cmd.Dir = a.opts.Dir
	cmd.Env = a.opts.Env
	if err := login.Run(ctx, cmd); err != nil {
		return acp.LoginResponse{}, fmt.Errorf("copilot login: %w", err)
	}
	// A running server does not notice the login.
	a.Restart()
	return a.Agent.Login(ctx, params)
}

// AuthStatus asks the server to authenticate, which it refuses when it has no
// login. That opens nothing.
func (a *Agent) AuthStatus(ctx context.Context, _ acp.AuthStatusRequest) (acp.AuthStatusResponse, error) {
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	_, err := a.Agent.Login(ctx, acp.LoginRequest{MethodId: loginMethod})
	return v1.AuthStatus(err, "GitHub Copilot"), nil
}
