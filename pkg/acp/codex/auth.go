package codex

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/adrianliechti/wingman-agent/pkg/acp"
)

const chatGPTLogin acp.AuthMethodId = "chatgpt"

type loginCompleted struct {
	LoginID *string `json:"loginId"`
	Success bool    `json:"success"`
	Error   *string `json:"error"`
}

// authMethods offers Codex's own login where the active provider uses it. A
// custom provider, such as a gateway, has credentials of its own.
func (a *Agent) authMethods(ctx context.Context) []acp.AuthMethod {
	ctx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	config, err := a.codex.configRead(ctx, configReadParams{})
	if err != nil || !usesOpenAILogin(config.Config) {
		return nil
	}
	return []acp.AuthMethod{{Agent: &acp.AuthMethodAgent{
		MethodId:    chatGPTLogin,
		Name:        "ChatGPT",
		Description: new("Sign in to Codex in the browser, as `codex login` does"),
	}}}
}

func usesOpenAILogin(config map[string]any) bool {
	id, _ := config["model_provider"].(string)
	if id == "" || id == "openai" {
		return true
	}
	providers, _ := config["model_providers"].(map[string]any)
	provider, _ := providers[id].(map[string]any)
	required, _ := provider["requires_openai_auth"].(bool)
	return required
}

// Login opens Codex's login page and waits until the user is done. Codex
// receives and keeps the credentials; the bridge never sees any.
func (a *Agent) Login(ctx context.Context, params acp.LoginRequest) (acp.LoginResponse, error) {
	if params.MethodId != chatGPTLogin {
		return acp.LoginResponse{}, acp.NewInvalidParams("unknown login method")
	}
	if !a.loginMu.TryLock() {
		return acp.LoginResponse{}, errors.New("a Codex login is already in progress")
	}
	defer a.loginMu.Unlock()
	ctx, cancel := context.WithTimeout(ctx, 10*time.Minute)
	defer cancel()

	// Listen first: Codex may finish before its answer has been read.
	done := make(chan loginCompleted, 8)
	a.setLoginDone(done)
	defer a.setLoginDone(nil)
	var login struct {
		LoginID string `json:"loginId"`
		AuthURL string `json:"authUrl"`
	}
	if err := a.codex.rpc.call(ctx, "account/login/start", map[string]string{"type": "chatgpt"}, &login); err != nil {
		return acp.LoginResponse{}, fmt.Errorf("start Codex login: %w", err)
	}
	// An attempt left open would keep Codex's callback port.
	abandon := func(err error) (acp.LoginResponse, error) {
		ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 3*time.Second)
		defer cancel()
		_ = a.codex.rpc.call(ctx, "account/login/cancel", map[string]string{"loginId": login.LoginID}, nil)
		return acp.LoginResponse{}, err
	}
	if err := a.openURL(login.AuthURL); err != nil {
		return abandon(fmt.Errorf("open the Codex login page: %w", err))
	}
	for {
		select {
		case result := <-done:
			if result.LoginID != nil && *result.LoginID != login.LoginID {
				continue
			}
			if !result.Success {
				detail := "the login was not completed"
				if result.Error != nil && *result.Error != "" {
					detail = *result.Error
				}
				return acp.LoginResponse{}, fmt.Errorf("Codex login: %s", detail)
			}
			a.loadModels(ctx)
			return acp.LoginResponse{}, nil
		case <-a.codex.rpc.done:
			return acp.LoginResponse{}, a.codex.rpc.closedError()
		case <-ctx.Done():
			return abandon(ctx.Err())
		}
	}
}

func (a *Agent) setLoginDone(done chan loginCompleted) {
	a.mu.Lock()
	a.loginDone = done
	a.mu.Unlock()
}

func (a *Agent) loginCompleted(params json.RawMessage) {
	var result loginCompleted
	if json.Unmarshal(params, &result) != nil {
		return
	}
	a.mu.Lock()
	done := a.loginDone
	a.mu.Unlock()
	select {
	case done <- result:
	default: // nobody waits for it
	}
}

func (a *Agent) Logout(ctx context.Context, _ acp.LogoutRequest) (acp.LogoutResponse, error) {
	if err := a.codex.rpc.call(ctx, "account/logout", nil, nil); err != nil {
		return acp.LogoutResponse{}, fmt.Errorf("Codex logout: %w", err)
	}
	return acp.LogoutResponse{}, nil
}

// Ask Codex about its active provider. The bridge never needs tokens or
// identifying information and must not trigger a credential refresh.
func (a *Agent) AuthStatus(ctx context.Context, _ acp.AuthStatusRequest) (acp.AuthStatusResponse, error) {
	probe, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	var account struct {
		Account *struct {
			Type string `json:"type"`
		} `json:"account"`
		Required *bool `json:"requiresOpenaiAuth"`
	}
	err := a.codex.rpc.call(probe, "account/read", map[string]bool{"refreshToken": false}, &account)
	status := acp.AuthStatusResponse{State: acp.AuthStateUnknown}
	if err != nil {
		// The request itself may be cancelled. Other failures, including
		// an older app-server without this method, leave the status unknown.
		return status, ctx.Err()
	}
	switch {
	case account.Account != nil && account.Account.Type != "":
		label := "Codex"
		switch account.Account.Type {
		case "apiKey":
			label = "OpenAI API key"
		case "chatgpt":
			label = "ChatGPT"
		case "amazonBedrock":
			label = "Amazon Bedrock"
		case "gcp":
			label = "Google Cloud"
		}
		return authenticated(label), nil
	case account.Required == nil:
	case *account.Required:
		status.State = acp.AuthStateUnauthenticated
	default:
		// No OpenAI login is required. A custom provider may still need
		// credentials of its own, independent of the user's Codex account.
		config, err := a.codex.configRead(probe, configReadParams{})
		if err != nil {
			return status, ctx.Err()
		}
		var env []string
		if a.cmd != nil {
			env = a.cmd.Environ()
		}
		status = providerAuthStatus(config.Config, env)
	}
	return status, nil
}

func authenticated(label string) acp.AuthStatusResponse {
	return acp.AuthStatusResponse{
		State:    acp.AuthStateAuthenticated,
		Accounts: []acp.AuthAccount{{Label: label, Active: new(true)}},
	}
}

func providerAuthStatus(config map[string]any, env []string) acp.AuthStatusResponse {
	id, _ := config["model_provider"].(string)
	providers, _ := config["model_providers"].(map[string]any)
	provider, _ := providers[id].(map[string]any)
	key, _ := provider["env_key"].(string)
	if key != "" && env != nil {
		for _, item := range env {
			if name, value, ok := strings.Cut(item, "="); ok && name == key && strings.TrimSpace(value) != "" {
				if id == "wingman" && key == "WINGMAN_TOKEN" && value == "-" {
					// The Wingman launcher uses "-" for an anonymous gateway.
					return acp.AuthStatusResponse{State: acp.AuthStateNotRequired}
				}
				return authenticated("Provider API key")
			}
		}
		return acp.AuthStatusResponse{State: acp.AuthStateUnauthenticated}
	}
	if token, _ := provider["experimental_bearer_token"].(string); strings.TrimSpace(token) != "" {
		return authenticated("Provider token")
	}
	if (id == "ollama" || id == "lmstudio") && provider == nil {
		return acp.AuthStatusResponse{State: acp.AuthStateNotRequired}
	}
	// A URL, header, helper or external credential store is opaque to us.
	return acp.AuthStatusResponse{State: acp.AuthStateUnknown}
}

func (a *Agent) publishAuthStatus(client acp.AuthStatusNotifier) {
	// Re-read after acquiring the lock. A delayed response must never
	// replace the status of a more recent account change.
	a.authUpdateMu.Lock()
	defer a.authUpdateMu.Unlock()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if status, err := a.AuthStatus(ctx, acp.AuthStatusRequest{}); err == nil {
		_ = client.AuthStatusUpdate(ctx, status)
	}
}
