package harness

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"

	"github.com/adrianliechti/wingman-agent/internal/provider"
	"github.com/adrianliechti/wingman-agent/internal/testenv"
	"github.com/adrianliechti/wingman-agent/pkg/harness/hook"
	"github.com/adrianliechti/wingman-agent/pkg/harness/tool"
	"github.com/adrianliechti/wingman-agent/pkg/settings"
)

func TestDerivedConfigScopesHooksToDelegatedAgents(t *testing.T) {
	var calls int
	cfg := &Config{Hooks: hook.Hooks{
		SessionStart:     []hook.SessionStart{nil},
		SessionEnd:       []hook.SessionEnd{nil},
		UserPromptSubmit: []hook.UserPromptSubmit{nil},
		Interrupt:        []hook.Interrupt{nil},
		PreToolUse: []hook.PreToolUse{func(context.Context, tool.ToolCall) (hook.PreToolUseOutcome, error) {
			calls++
			return hook.PreToolUseOutcome{}, nil
		}},
	}}
	child := cfg.Derive()
	if len(child.Hooks.SessionStart)+len(child.Hooks.SessionEnd)+len(child.Hooks.UserPromptSubmit)+len(child.Hooks.Interrupt) != 0 {
		t.Fatal("delegated agent inherited top-level lifecycle hooks")
	}
	if len(child.Hooks.PreToolUse) != 1 {
		t.Fatal("delegated agent lost the tool hook")
	}
	_, _ = child.Hooks.PreToolUse[0](t.Context(), tool.ToolCall{})
	child.Hooks.PreToolUse[0] = nil
	_, _ = cfg.Hooks.PreToolUse[0](t.Context(), tool.ToolCall{})
	if calls != 2 || len(cfg.Hooks.SessionStart) != 1 {
		t.Fatal("deriving a child changed the parent's hooks")
	}
}

func TestConfigFromEnvironmentSnapshotsModelAndEffort(t *testing.T) {
	t.Setenv("OTEL_SDK_DISABLED", "true")
	t.Setenv("WINGMAN_OUTPUT_TOKEN_BUDGET", "")
	t.Setenv("WINGMAN_TASK_MAX_TOKENS", "")
	t.Setenv("WINGMAN_TASK_TIMEOUT", "")
	t.Setenv("WINGMAN_MODEL", "gpt-6-sol")
	t.Setenv("WINGMAN_EFFORT", " HIGH ")
	cfg, err := ConfigFromEnvironment()
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("WINGMAN_MODEL", "changed-model")
	t.Setenv("WINGMAN_EFFORT", "low")
	if cfg.Model() != "gpt-6-sol" || cfg.Effort() != "high" {
		t.Fatalf("startup selection changed: model=%q effort=%q", cfg.Model(), cfg.Effort())
	}
}

func TestContextWindowFor(t *testing.T) {
	unsetEnv(t, "WINGMAN_CONTEXT_WINDOW")
	unsetEnv(t, "WINGMAN_CONTEXT_WINDOW_MODE")
	unsetEnv(t, "WINGMAN_LARGE_CONTEXT")

	cases := []struct {
		model string
		want  int
	}{
		{"claude-sonnet-5-5", 1_000_000},
		{"claude-haiku-5-5", 1_000_000},
		{"claude-opus-5-5", 1_000_000},
		{"claude-fable-5-2", 1_000_000},
		{"gpt-5.6-sol", 272_000},
		{"gpt-5.6-terra", 272_000},
		{"gpt-5.4-nano", DefaultContextWindow},
		{"gpt-4.1-mini", DefaultContextWindow},
		{"gemini-2.5-pro", DefaultContextWindow},
		{"gemini-4-carbon", 200_000},
		{"gemini-4-neon", 200_000},
		{"glm-5.3", 1_000_000},
		{"kimi-k3", 1_048_576},
		{"grok-4.6", 200_000},
		{"deepseek-v4.1-flash", 1_000_000},
		{"mistral-small-2603", 256_000},
		{"qwen3.8:27b-mlx", 262_144},
		{"qwen4-max", 1_000_000},
		{"GPT-5.6-SOL", 272_000},
		{"some-unknown-model", DefaultContextWindow},
		{"", DefaultContextWindow},
	}

	for _, tc := range cases {
		if got := ContextWindowFor(tc.model); got != tc.want {
			t.Errorf("ContextWindowFor(%q) = %d, want %d", tc.model, got, tc.want)
		}
	}

	t.Setenv("WINGMAN_CONTEXT_WINDOW_MODE", "full")
	for modelID, want := range map[string]int{"gpt-5.6-sol": 1_050_000, "grok-4.6": 500_000} {
		if got := ContextWindowFor(modelID); got != want {
			t.Errorf("ContextWindowFor(%q) with full context mode = %d, want %d", modelID, got, want)
		}
	}
}

func TestDefaultComplexModelAcceptsLegacyEnvironment(t *testing.T) {
	t.Setenv("WINGMAN_MODEL_PLAN", "legacy-complex")
	t.Setenv("WINGMAN_MODEL_COMPLEX", "")
	if got := DefaultComplexModel(); got != "legacy-complex" {
		t.Fatalf("legacy complex model = %q", got)
	}
	t.Setenv("WINGMAN_MODEL_COMPLEX", "explicit-complex")
	if got := DefaultComplexModel(); got != "explicit-complex" {
		t.Fatalf("complex model precedence = %q", got)
	}
	t.Setenv("WINGMAN_EFFORT", "medium")
	t.Setenv("WINGMAN_EFFORT_PLAN", "max")
	if got := DefaultEffort(); got != "medium" {
		t.Fatalf("legacy plan effort affected session: %q", got)
	}
}

func TestContextWindowForEnvironmentOverride(t *testing.T) {
	t.Setenv("WINGMAN_CONTEXT_WINDOW", " 131072 ")
	t.Setenv("WINGMAN_CONTEXT_WINDOW_MODE", "full")
	t.Setenv("WINGMAN_LARGE_CONTEXT", "1")

	for _, modelID := range []string{"qwen3.8:27b-mlx", "gpt-5.6-sol", "some-unknown-model", ""} {
		if got := ContextWindowFor(modelID); got != 131_072 {
			t.Errorf("ContextWindowFor(%q) = %d, want environment override 131072", modelID, got)
		}
	}
}

func TestContextWindowForIgnoresInvalidEnvironmentOverride(t *testing.T) {
	t.Setenv("WINGMAN_CONTEXT_WINDOW_MODE", "")
	t.Setenv("WINGMAN_LARGE_CONTEXT", "")

	for _, value := range []string{"invalid", "0", "-1"} {
		t.Run(value, func(t *testing.T) {
			t.Setenv("WINGMAN_CONTEXT_WINDOW", value)
			if got := ContextWindowFor("qwen3.8"); got != 262_144 {
				t.Errorf("ContextWindowFor(qwen3.8) = %d, want catalog fallback 262144", got)
			}
		})
	}
}

func TestUtilityModelNameUsesRoleModelThenMainFallback(t *testing.T) {
	cfg := &Config{
		Model: func() string { return "main-model" },
		RoleModel: func(role string) (ModelOption, bool) {
			if role != "utility" {
				t.Fatalf("role = %q, want utility", role)
			}
			return ModelOption{ID: "utility-model"}, true
		},
	}
	if got := cfg.utilityModelName(); got != "utility-model" {
		t.Fatalf("utility model = %q", got)
	}

	cfg.RoleModel = func(string) (ModelOption, bool) {
		return ModelOption{}, false
	}
	if got := cfg.utilityModelName(); got != "main-model" {
		t.Fatalf("utility fallback = %q", got)
	}

	derived := cfg.Derive()
	if derived.RoleModel == nil || derived.utilityModelName() != "main-model" {
		t.Fatal("derived config lost its role resolver or main fallback")
	}
}

func TestCreateClientUsesOpenAIBeforeOllama(t *testing.T) {
	expectedAuth := "Bearer openai-secret"
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/models" {
			t.Errorf("request path = %q, want /v1/models", r.URL.Path)
		}
		if got := r.Header.Get("Authorization"); got != expectedAuth {
			t.Errorf("Authorization = %q, want %q", got, expectedAuth)
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"object":"list","data":[]}`))
	}))
	t.Cleanup(server.Close)

	unsetEnv(t, "WINGMAN_URL")
	t.Setenv("OLLAMA_HOST", "http://127.0.0.1:1")
	t.Setenv("OLLAMA_API_KEY", "ollama-secret")
	t.Setenv("OPENROUTER_API_KEY", "openrouter-secret")
	t.Setenv("OPENAI_API_KEY", "openai-secret")
	t.Setenv("OPENAI_BASE_URL", server.URL+"/v1")

	client := newTestConfig(t).client
	if _, err := client.Models.List(context.Background()); err != nil {
		t.Fatalf("list OpenAI models: %v", err)
	}
}

func TestCreateClientUsesOllamaWithoutOpenAIKey(t *testing.T) {
	expectedAuth := "Bearer ollama-secret"
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/models" {
			t.Errorf("request path = %q, want /v1/models", r.URL.Path)
		}
		if got := r.Header.Get("Authorization"); got != expectedAuth {
			t.Errorf("Authorization = %q, want %q", got, expectedAuth)
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"object":"list","data":[]}`))
	}))
	t.Cleanup(server.Close)

	unsetEnv(t, "WINGMAN_URL")
	unsetEnv(t, "OPENAI_API_KEY")
	unsetEnv(t, "OPENROUTER_API_KEY")
	t.Setenv("OLLAMA_HOST", server.URL)
	t.Setenv("OLLAMA_API_KEY", "ollama-secret")

	client := newTestConfig(t).client
	if _, err := client.Models.List(context.Background()); err != nil {
		t.Fatalf("list Ollama models: %v", err)
	}

	t.Setenv("OLLAMA_API_KEY", "")
	expectedAuth = "Bearer -"
	client = newTestConfig(t).client
	if _, err := client.Models.List(context.Background()); err != nil {
		t.Fatalf("list Ollama models with fallback key: %v", err)
	}
}

func TestClientConfigProviderPriorityAndFallback(t *testing.T) {
	testenv.WingmanHome(t)
	for _, name := range []string{
		"WINGMAN_URL", "WINGMAN_TOKEN", "OPENAI_API_KEY", "OPENAI_BASE_URL",
		"OPENROUTER_API_KEY", "OLLAMA_HOST", "OLLAMA_API_KEY",
	} {
		unsetEnv(t, name)
	}

	t.Setenv("OLLAMA_HOST", "ollama.test")
	t.Setenv("OLLAMA_API_KEY", "ollama-secret")
	t.Setenv("OPENROUTER_API_KEY", "openrouter-secret")
	t.Setenv("OPENAI_API_KEY", "openai-secret")
	t.Setenv("OPENAI_BASE_URL", "https://openai.test/v1")
	t.Setenv("WINGMAN_URL", "https://wingman.test/")
	t.Setenv("WINGMAN_TOKEN", "wingman-secret")

	assertClientConfig(t, "https://wingman.test/v1", "wingman-secret")
	unsetEnv(t, "WINGMAN_URL")
	assertClientConfig(t, "https://openai.test/v1", "openai-secret")
	unsetEnv(t, "OPENAI_API_KEY")
	assertClientConfig(t, "https://openrouter.ai/api/v1", "openrouter-secret")
	unsetEnv(t, "OPENROUTER_API_KEY")
	assertClientConfig(t, "http://ollama.test/v1", "ollama-secret")
	unsetEnv(t, "OLLAMA_HOST")
	unsetEnv(t, "OLLAMA_API_KEY")
	assertClientConfig(t, "http://localhost:4242/v1", "wingman-secret")
	unsetEnv(t, "WINGMAN_TOKEN")
	assertClientConfig(t, "http://localhost:4242/v1", "-")
}

func TestClientConfigIgnoresBlankProviders(t *testing.T) {
	testenv.WingmanHome(t)
	for _, name := range []string{"WINGMAN_URL", "WINGMAN_TOKEN", "OPENAI_API_KEY", "OPENAI_BASE_URL", "OPENROUTER_API_KEY", "OLLAMA_HOST", "OLLAMA_API_KEY"} {
		t.Setenv(name, " \t")
	}
	assertClientConfig(t, "http://localhost:4242/v1", "-")
	if got := telemetryOptions(testProvider(t)).ProviderName; got != "wingman" {
		t.Fatalf("provider = %s", got)
	}
	t.Setenv("OPENAI_API_KEY", " openai-token ")
	assertClientConfig(t, "https://api.openai.com/v1", "openai-token")
	if got := telemetryOptions(testProvider(t)).ProviderName; got != "openai" {
		t.Fatalf("provider = %s", got)
	}
	t.Setenv("WINGMAN_URL", " https://gateway.test/prefix/ ")
	t.Setenv("WINGMAN_TOKEN", " gateway-token ")
	assertClientConfig(t, "https://gateway.test/prefix/v1", "gateway-token")
}

func TestDefaultTelemetryOptionsFollowBackend(t *testing.T) {
	testenv.WingmanHome(t)
	for _, name := range []string{
		"WINGMAN_URL", "WINGMAN_TOKEN", "OPENAI_API_KEY", "OPENAI_BASE_URL",
		"OPENROUTER_API_KEY", "OLLAMA_HOST", "OLLAMA_API_KEY",
	} {
		unsetEnv(t, name)
	}

	t.Run("fallback", func(t *testing.T) {
		opts := telemetryOptions(testProvider(t))
		if opts.ServiceName != "" || opts.ProviderName != "wingman" || opts.ServerAddress != "localhost" || opts.ServerPort != 4242 {
			t.Fatalf("telemetry options = %+v", opts)
		}
	})

	t.Run("OpenAI", func(t *testing.T) {
		t.Setenv("OPENAI_API_KEY", "test")
		t.Setenv("OPENAI_BASE_URL", "https://openai.test/v1")
		opts := telemetryOptions(testProvider(t))
		if opts.ProviderName != "openai" || opts.ServerAddress != "openai.test" || opts.ServerPort != 443 {
			t.Fatalf("telemetry options = %+v", opts)
		}
	})

	t.Run("Ollama", func(t *testing.T) {
		t.Setenv("OLLAMA_HOST", "ollama.test")
		opts := telemetryOptions(testProvider(t))
		if opts.ProviderName != "ollama" || opts.ServerAddress != "ollama.test" || opts.ServerPort != 80 {
			t.Fatalf("telemetry options = %+v", opts)
		}
	})
}

func newTestConfig(t *testing.T) *Config {
	t.Helper()
	cfg, err := ConfigFromEnvironment()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = cfg.Telemetry.Shutdown(context.Background()) })
	return cfg
}
func testProvider(t *testing.T) provider.Endpoint {
	t.Helper()
	endpoint, err := configuredProvider()
	if err != nil {
		t.Fatal(err)
	}
	return endpoint
}

func assertClientConfig(t *testing.T, wantBaseURL, wantToken string) {
	t.Helper()
	endpoint := testProvider(t)
	baseURL, token := endpoint.BaseURL, endpoint.Token
	if baseURL != wantBaseURL || token != wantToken {
		t.Fatalf("provider endpoint = (%q, %q), want (%q, %q)", baseURL, token, wantBaseURL, wantToken)
	}
}

func TestOllamaAPIKeyDefaultsToCloudHost(t *testing.T) {
	for _, name := range []string{"WINGMAN_URL", "OPENAI_API_KEY", "OPENROUTER_API_KEY", "OLLAMA_HOST"} {
		unsetEnv(t, name)
	}
	t.Setenv("OLLAMA_API_KEY", "ollama-secret")
	assertClientConfig(t, "https://ollama.com/v1", "ollama-secret")
	if name, _, ok := ProviderFromEnvironment(); !ok || name != "OLLAMA_API_KEY" {
		t.Fatalf("provider variable: %q, %t", name, ok)
	}
}

func TestRunningAgentKeepsConfiguredContextWindow(t *testing.T) {
	t.Setenv("WINGMAN_URL", "https://fixture.invalid")
	t.Setenv("WINGMAN_CONTEXT_WINDOW", "131072")
	fromEnvironment := newTestConfig(t)
	t.Setenv("WINGMAN_CONTEXT_WINDOW", "8192")
	for _, cfg := range []*Config{fromEnvironment, fromEnvironment.Derive()} {
		if got := (&Agent{Config: cfg}).ContextStats().Window; got != 131072 {
			t.Fatalf("startup override changed to %d", got)
		}
	}
	if got := (&Agent{Config: &Config{}}).ContextStats().Window; got != DefaultContextWindow {
		t.Fatalf("explicit configuration inherited %d", got)
	}
}

func unsetEnv(t *testing.T, name string) {
	t.Helper()

	old, existed := os.LookupEnv(name)
	if err := os.Unsetenv(name); err != nil {
		t.Fatalf("unset %s: %v", name, err)
	}

	t.Cleanup(func() {
		if existed {
			_ = os.Setenv(name, old)
		} else {
			_ = os.Unsetenv(name)
		}
	})
}

func TestStoredProviderYieldsToTheEnvironment(t *testing.T) {
	home := testenv.WingmanHome(t)
	for _, name := range []string{"WINGMAN_URL", "OPENAI_API_KEY", "OPENAI_BASE_URL", "OPENROUTER_API_KEY", "OLLAMA_HOST", "OLLAMA_API_KEY"} {
		unsetEnv(t, name)
	}
	t.Setenv("OTEL_SDK_DISABLED", "true")
	if err := settings.SaveProvider(&settings.Provider{Type: "openai", URL: "https://stored.test/v1", Token: "stored"}); err != nil {
		t.Fatal(err)
	}
	assertClientConfig(t, "https://stored.test/v1", "stored")
	if opts := telemetryOptions(testProvider(t)); opts.ProviderName != "openai" || opts.ServerAddress != "stored.test" {
		t.Errorf("telemetry options = %+v", opts)
	}
	if _, _, ok := ProviderFromEnvironment(); ok {
		t.Error("the environment names no provider")
	}

	if err := os.WriteFile(filepath.Join(home, "provider.json"), []byte("{"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := ConfigFromEnvironment(); err == nil {
		t.Error("ignored a broken provider file")
	}
	t.Setenv("OLLAMA_API_KEY", "env")
	if variable, _, ok := ProviderFromEnvironment(); !ok || variable != "OLLAMA_API_KEY" {
		t.Errorf("variable %q", variable)
	}
	if _, err := ConfigFromEnvironment(); err != nil {
		t.Errorf("a provider of the environment needs no file: %v", err)
	}
}

func TestRunningAgentKeepsFullContextMode(t *testing.T) {
	t.Setenv("WINGMAN_URL", "https://fixture.invalid")
	t.Setenv("WINGMAN_CONTEXT_WINDOW", "")
	t.Setenv("WINGMAN_CONTEXT_WINDOW_MODE", "full")
	cfg := newTestConfig(t)
	t.Setenv("WINGMAN_CONTEXT_WINDOW_MODE", "threshold")
	for _, current := range []*Config{cfg, cfg.Derive()} {
		if got := current.contextWindowFor("gpt-5.6-sol"); got != 1_050_000 {
			t.Fatalf("configured full window changed to %d", got)
		}
	}
	t.Setenv("WINGMAN_CONTEXT_WINDOW_MODE", "full")
	if got := (&Config{}).contextWindowFor("gpt-5.6-sol"); got != 272_000 {
		t.Fatalf("explicit configuration inherited host window: %d", got)
	}
}

func TestConfigWithoutClientRejectsModelCalls(t *testing.T) {
	cfg := &Config{}
	if _, err := cfg.Models(t.Context()); err != errMissingClient {
		t.Fatalf("model discovery: %v", err)
	}
	if _, err := cfg.Generate(t.Context(), GenerateOptions{}); err != errMissingClient {
		t.Fatalf("generation: %v", err)
	}
	if cfg.Transcriber("voice") != nil || cfg.Realtime("voice") != nil {
		t.Fatal("audio enabled without a model client")
	}
}
