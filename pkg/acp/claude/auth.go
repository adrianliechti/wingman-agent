package claude

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os/exec"
	"strings"
	"time"

	"github.com/adrianliechti/wingman-agent/internal/process"
	"github.com/adrianliechti/wingman-agent/pkg/acp"
)

const (
	loginSubscription acp.AuthMethodId = "claude-ai-login"
	loginConsole      acp.AuthMethodId = "console-login"

	loginTimeout = 10 * time.Minute
)

// authMethods are the logins of the user's own Claude Code. The CLI runs each
// of them and keeps the credentials; the bridge never sees any.
func (a *Agent) authMethods() []acp.AuthMethod {
	if a.externalAuth {
		return nil
	}
	return []acp.AuthMethod{
		{Agent: &acp.AuthMethodAgent{
			MethodId:    loginSubscription,
			Name:        "Claude subscription",
			Description: new("Sign in to Claude Code in the browser, as `claude auth login` does"),
		}},
		{Agent: &acp.AuthMethodAgent{
			MethodId:    loginConsole,
			Name:        "Anthropic Console",
			Description: new("Sign in to Claude Code with API usage billing, as `claude auth login --console` does"),
		}},
	}
}

func (a *Agent) authCommand(ctx context.Context, args ...string) *exec.Cmd {
	cmd := exec.CommandContext(ctx, a.path, append([]string{"auth"}, args...)...)
	cmd.WaitDelay = 2 * time.Second
	process.Hide(cmd)
	cmd.Dir = a.defaultCwd
	if a.env != nil {
		cmd.Env = a.env
	}
	return cmd
}

// Login has the CLI open its own login page and waits until the user is done.
func (a *Agent) Login(ctx context.Context, params acp.LoginRequest) (acp.LoginResponse, error) {
	flag := ""
	if !a.externalAuth {
		flag = map[acp.AuthMethodId]string{loginSubscription: "--claudeai", loginConsole: "--console"}[params.MethodId]
	}
	if flag == "" {
		return acp.LoginResponse{}, acp.NewInvalidParams("unknown login method")
	}
	if !a.loginMu.TryLock() {
		return acp.LoginResponse{}, errors.New("a Claude Code login is already in progress")
	}
	defer a.loginMu.Unlock()
	ctx, cancel := context.WithTimeout(ctx, loginTimeout)
	defer cancel()
	if err := a.runAuth(ctx, "login", flag); err != nil {
		return acp.LoginResponse{}, err
	}
	a.authChanged(ctx)
	return acp.LoginResponse{}, nil
}

func (a *Agent) Logout(ctx context.Context, _ acp.LogoutRequest) (acp.LogoutResponse, error) {
	if a.externalAuth {
		return acp.LogoutResponse{}, nil
	}
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	if err := a.runAuth(ctx, "logout"); err != nil {
		return acp.LogoutResponse{}, err
	}
	a.authChanged(ctx)
	return acp.LogoutResponse{}, nil
}

func (a *Agent) runAuth(ctx context.Context, args ...string) error {
	output, err := a.authCommand(ctx, args...).CombinedOutput()
	if err == nil {
		return nil
	}
	if ctx.Err() != nil {
		return ctx.Err()
	}
	// Leave out the lines with the login page: its URL belongs to one attempt.
	detail := ""
	for line := range strings.Lines(string(output)) {
		if line = strings.TrimSpace(line); line != "" && !strings.Contains(line, "://") {
			detail = line
		}
	}
	return fmt.Errorf("claude auth %s: %s", args[0], cmp.Or(detail, err.Error()))
}

// authChanged forgets what the CLI offered under the previous account.
func (a *Agent) authChanged(ctx context.Context) {
	a.modelsMu.Lock()
	a.modelsLoaded = false
	a.modelsMu.Unlock()
	if client, ok := a.conn.(acp.AuthStatusNotifier); ok {
		if status, err := a.AuthStatus(ctx, acp.AuthStatusRequest{}); err == nil {
			_ = client.AuthStatusUpdate(ctx, status)
		}
	}
}

// AuthStatus names the kind of account the CLI uses, never whose it is.
func (a *Agent) AuthStatus(ctx context.Context, _ acp.AuthStatusRequest) (acp.AuthStatusResponse, error) {
	probe, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	var stdout bytes.Buffer
	cmd := a.authCommand(probe, "status", "--json")
	cmd.Stdout = &stdout
	// Without a login the CLI fails, yet still answers.
	_ = cmd.Run()
	return parseAuthStatus(stdout.Bytes()), ctx.Err()
}

func parseAuthStatus(data []byte) acp.AuthStatusResponse {
	var account struct {
		LoggedIn     *bool  `json:"loggedIn"`
		Method       string `json:"authMethod"`
		Provider     string `json:"apiProvider"`
		Subscription string `json:"subscriptionType"`
	}
	if json.Unmarshal(data, &account) != nil || account.LoggedIn == nil {
		return acp.AuthStatusResponse{State: acp.AuthStateUnknown}
	}
	external := account.Provider != "" && account.Provider != "firstParty"
	if !*account.LoggedIn {
		if external {
			// The provider has credentials of its own, which the CLI does not report.
			return acp.AuthStatusResponse{State: acp.AuthStateUnknown}
		}
		return acp.AuthStatusResponse{State: acp.AuthStateUnauthenticated}
	}
	label := "Claude Code"
	switch {
	case external:
		label = account.Provider
	case account.Method == "claude.ai" || account.Subscription != "":
		label = "Claude subscription"
	case strings.Contains(account.Method, "api_key"):
		label = "Anthropic API key"
	}
	return acp.AuthStatusResponse{
		State:    acp.AuthStateAuthenticated,
		Accounts: []acp.AuthAccount{{Label: label, Active: new(true)}},
	}
}
