package harness

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"net/url"
	"strconv"
	"strings"

	"github.com/adrianliechti/wingman-agent/internal/feature"
	"github.com/adrianliechti/wingman-agent/internal/hostenv"
	"github.com/adrianliechti/wingman-agent/internal/provider"
	"github.com/adrianliechti/wingman-agent/pkg/settings"
	"github.com/adrianliechti/wingman-agent/pkg/telemetry"
)

// ConfigFromEnvironment reads provider, model and limit settings once at
// startup. The caller owns the returned telemetry pipeline.
func ConfigFromEnvironment() (*Config, error) {
	endpoint, err := configuredProvider()
	if err != nil {
		return nil, err
	}
	limits, err := hostenv.TaskLimits()
	if err != nil {
		return nil, err
	}
	client := provider.NewOpenAIClient(endpoint.BaseURL, endpoint.Token)
	tel, err := telemetry.NewFromEnvironment(context.Background(), telemetryOptions(endpoint))
	if err != nil {
		return nil, fmt.Errorf("configure OpenTelemetry: %w", err)
	}

	models := hostenv.ModelDefaults()
	cfg := NewConfig(client)
	cfg.Telemetry = tel
	cfg.DecisionModel = models.Decision
	cfg.ContextWindow = hostenv.ContextWindow()
	cfg.FullContextWindow = feature.FullContextWindow()
	cfg.OutputTokenBudget = limits.OutputTokenBudget
	cfg.MaxTaskTokens = limits.MaxTaskTokens
	cfg.MaxTaskDuration = limits.MaxTaskDuration
	if models.Default != "" {
		cfg.Model = func() string { return models.Default }
	}
	if models.Effort != "" {
		cfg.Effort = func() string { return models.Effort }
	}
	return cfg, nil
}

func configuredProvider() (provider.Endpoint, error) {
	if endpoint, ok := provider.FromEnvironment(); ok {
		return endpoint, nil
	}
	stored, err := settings.LoadProvider()
	if err != nil {
		return provider.Endpoint{}, err
	}
	if stored != nil {
		return provider.Endpoint{Name: cmp.Or(stored.Type, "wingman"), BaseURL: stored.URL, Token: cmp.Or(stored.Token, "-")}, nil
	}
	root, token := provider.Wingman("", "")
	return provider.Endpoint{Name: "wingman", BaseURL: root + "/v1", Token: token}, nil
}

// ProviderFromEnvironment reports the variable that overrides stored settings.
func ProviderFromEnvironment() (variable, baseURL string, ok bool) {
	endpoint, ok := provider.FromEnvironment()
	return endpoint.Variable, endpoint.BaseURL, ok
}

// CheckProvider reports why a provider cannot be used.
func CheckProvider(ctx context.Context, value settings.Provider) error {
	ids, err := provider.ModelIDs(ctx, provider.NewOpenAIClient(value.URL, cmp.Or(value.Token, "-")))
	if err == nil && len(ids) == 0 {
		err = errors.New("it offers no models")
	}
	return err
}

func telemetryOptions(endpoint provider.Endpoint) telemetry.Options {
	opts := telemetry.Options{AgentName: "wingman", ProviderName: endpoint.Name}
	if parsed, err := url.Parse(endpoint.BaseURL); err == nil {
		opts.ServerAddress = parsed.Hostname()
		if port := parsed.Port(); port != "" {
			opts.ServerPort, _ = strconv.Atoi(port)
		} else {
			switch strings.ToLower(parsed.Scheme) {
			case "http":
				opts.ServerPort = 80
			case "https":
				opts.ServerPort = 443
			}
		}
	}
	return opts
}

// ContextWindowFor resolves a model for native callers without a Config.
func ContextWindowFor(id string) int {
	cfg := Config{ContextWindow: hostenv.ContextWindow(), FullContextWindow: feature.FullContextWindow()}
	return cfg.contextWindowFor(id)
}

// DefaultModel returns the model requested via environment; WINGMAN_MODEL
// takes priority over the OpenAI-standard OPENAI_DEFAULT_MODEL.
func DefaultModel() string {
	return hostenv.ModelDefaults().Default
}

// DefaultComplexModel selects the model for explicit complex subagent tasks.
// WINGMAN_MODEL_PLAN remains a legacy alias; neither setting changes Plan mode.
func DefaultComplexModel() string {
	return hostenv.ModelDefaults().Complex
}

// DefaultUtilityModel returns the model for internal utility calls (recaps,
// compaction summaries); empty selects the smallest available automatically.
func DefaultUtilityModel() string {
	return hostenv.ModelDefaults().Utility
}

// DefaultTranscribeModel returns the speech-to-text model pinned via
// WINGMAN_MODEL_TRANSCRIBE; empty selects one from the available models.
func DefaultTranscribeModel() string {
	return hostenv.ModelDefaults().Transcribe
}

// DefaultRealtimeModel pins voice conversation to a deployment when discovery
// is unavailable or a particular speech model is preferred.
func DefaultRealtimeModel() string {
	return hostenv.ModelDefaults().Realtime
}

// DefaultEffort returns the reasoning effort requested via WINGMAN_EFFORT.
// Empty (or "auto") leaves the model's default in place. Unrecognized
// values are ignored so a typo cannot silently pin an unexpected effort.
func DefaultEffort() string {
	return hostenv.ModelDefaults().Effort
}
