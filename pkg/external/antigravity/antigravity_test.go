package antigravity

import (
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"testing"

	"github.com/adrianliechti/wingman-agent/internal/testenv"
	"github.com/adrianliechti/wingman-agent/pkg/model"
)

func TestConfigDirUsesWingmanHome(t *testing.T) {
	home := testenv.WingmanHome(t)

	got, err := ConfigDir()
	if err != nil {
		t.Fatal(err)
	}
	if want := filepath.Join(home, "antigravity"); got != want {
		t.Fatalf("ConfigDir() = %q, want %q", got, want)
	}
}

func TestBuildArgsSelectsDefaultModel(t *testing.T) {
	cfg := &AntigravityConfig{Model: "gemini-4-neon"}

	for _, tc := range []struct {
		args []string
		want []string
	}{
		{nil, []string{"--gemini_dir", "/d", "--app_data_dir", "antigravity-cli", "--model", "gemini-4-neon"}},
		{[]string{"-p", "hi"}, []string{"--gemini_dir", "/d", "--app_data_dir", "antigravity-cli", "--model", "gemini-4-neon", "-p", "hi"}},
		{[]string{"--model=gemini-4-carbon"}, []string{"--gemini_dir", "/d", "--app_data_dir", "antigravity-cli", "--model=gemini-4-carbon"}},
		{[]string{"mcp", "list"}, []string{"--gemini_dir", "/d", "--app_data_dir", "antigravity-cli", "mcp", "list"}},
	} {
		if got := BuildArgs("/d", cfg, tc.args); !slices.Equal(got, tc.want) {
			t.Errorf("BuildArgs(%q) = %q, want %q", tc.args, got, tc.want)
		}
	}
}

func TestBuildEnvUsesGatewayMode(t *testing.T) {
	cfg := &AntigravityConfig{BaseURL: "http://gateway", AuthToken: "token", Models: []model.Model{{ID: "gemini-4-neon"}}}
	env := BuildEnv([]string{"GEMINI_API_KEY=user", "GOOGLE_GEMINI_BASE_URL=http://other", "AGY_ADC_AUTH=true", "PATH=/bin"}, cfg)

	for _, want := range []string{"PATH=/bin", "AGY_LLM_GATEWAY_URL=http://gateway", "AGY_LLM_GATEWAY_API_KEY=token", "AGY_LLM_GATEWAY_MODELS=gemini-4-neon", "AGY_CLI_DISABLE_AUTO_UPDATE=1"} {
		if !slices.Contains(env, want) {
			t.Errorf("BuildEnv() = %q, missing %q", env, want)
		}
	}
	for _, unwanted := range []string{"GEMINI_API_KEY=user", "GOOGLE_GEMINI_BASE_URL=http://other", "AGY_ADC_AUTH=true"} {
		if slices.Contains(env, unwanted) {
			t.Errorf("BuildEnv() = %q, kept %q", env, unwanted)
		}
	}
}

func TestGatewayModelsListsEveryLevelDefaultFirst(t *testing.T) {
	models := []model.Model{
		{ID: "gemini-4-neon", Effort: "medium", Efforts: []string{"low", "medium", "high"}},
		{ID: "gemini-4-carbon", Efforts: []string{"none", "low"}},
		{ID: "gemini-4-plain"},
	}
	want := "gemini-4-neon-medium,gemini-4-neon-low,gemini-4-neon-high,gemini-4-carbon-low,gemini-4-plain"
	if got := gatewayModels(models); got != want {
		t.Fatalf("gatewayModels() = %q, want %q", got, want)
	}
}

func TestWriteSettingsKeepsAntigravityState(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "antigravity-cli", "settings.json")
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(`{"trustedWorkspaces":["/src"],"modelProvider":"gemini","customModelsConfig":{"customModels":{"stale":{}}}}`), 0o600); err != nil {
		t.Fatal(err)
	}

	if err := WriteSettings(dir); err != nil {
		t.Fatal(err)
	}

	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var got map[string]any
	if err := json.Unmarshal(data, &got); err != nil {
		t.Fatal(err)
	}

	if !slices.Equal(got["trustedWorkspaces"].([]any), []any{"/src"}) {
		t.Errorf("trustedWorkspaces = %v, want it kept", got["trustedWorkspaces"])
	}
	if got["enableTelemetry"] != false {
		t.Errorf("enableTelemetry = %v, want false", got["enableTelemetry"])
	}
	for _, key := range []string{"modelProvider", "customModelsConfig"} {
		if _, ok := got[key]; ok {
			t.Errorf("settings kept %s, which would override the gateway", key)
		}
	}
}
