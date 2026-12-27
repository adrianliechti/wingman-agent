package codex

import (
	"context"
	"strings"
	"time"

	"github.com/adrianliechti/wingman-agent/pkg/acp"
)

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
