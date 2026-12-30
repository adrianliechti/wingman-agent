// Package copilot bridges GitHub Copilot's ACP v1 server, `copilot --acp`, to
// ACP v2, and adds a login: the server itself only takes up one made with
// `copilot login`.
package copilot

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"io"
	"os/exec"
	"strings"
	"sync"
	"time"

	"github.com/adrianliechti/wingman-agent/internal/process"
	"github.com/adrianliechti/wingman-agent/pkg/acp"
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
		Name: "copilot", Path: opts.Path, Args: []string{"--acp", "--stdio"}, Dir: opts.Dir, Env: opts.Env, Stderr: opts.Stderr,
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
// has the server take the login up.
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
	if output, err := cmd.CombinedOutput(); err != nil {
		if ctx.Err() != nil {
			return acp.LoginResponse{}, ctx.Err()
		}
		// Leave out the lines with the login page: its URL belongs to one attempt.
		detail := ""
		for line := range strings.Lines(string(output)) {
			if line = strings.TrimSpace(line); line != "" && !strings.Contains(line, "://") {
				detail = line
			}
		}
		return acp.LoginResponse{}, fmt.Errorf("copilot login: %s", cmp.Or(detail, err.Error()))
	}
	return a.Agent.Login(ctx, params)
}

// AuthStatus has the server take up the user's login, which it refuses when
// there is none. That opens nothing.
func (a *Agent) AuthStatus(ctx context.Context, _ acp.AuthStatusRequest) (acp.AuthStatusResponse, error) {
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	_, err := a.Agent.Login(ctx, acp.LoginRequest{MethodId: loginMethod})
	if err == nil {
		return acp.AuthStatusResponse{
			State:    acp.AuthStateAuthenticated,
			Accounts: []acp.AuthAccount{{Label: "GitHub Copilot", Active: new(true)}},
		}, nil
	}
	if refused, ok := errors.AsType[*acp.RequestError](err); ok && refused.Code == acp.CodeAuthRequired {
		return acp.AuthStatusResponse{State: acp.AuthStateUnauthenticated}, nil
	}
	return acp.AuthStatusResponse{State: acp.AuthStateUnknown}, nil
}
