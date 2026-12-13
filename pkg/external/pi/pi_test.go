package pi

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/adrianliechti/wingman-agent/internal/testenv"
	"github.com/adrianliechti/wingman-agent/pkg/model"
)

func TestWriteModelsDescribesCatalogLimits(t *testing.T) {
	dir := t.TempDir()
	cfg := &PiConfig{BaseURL: "http://gateway/", AuthToken: "token", Models: []string{"gpt-6.2-sol", "glm-5.4", "unknown-model"}}
	if err := WriteModels(dir, cfg); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(filepath.Join(dir, "models.json"))
	if err != nil {
		t.Fatal(err)
	}
	var doc struct {
		Providers map[string]struct {
			BaseURL string `json:"baseUrl"`
			Models  []struct {
				ID               string             `json:"id"`
				Reasoning        bool               `json:"reasoning"`
				ThinkingLevelMap map[string]*string `json:"thinkingLevelMap"`
				Input            []string           `json:"input"`
				ContextWindow    int                `json:"contextWindow"`
				MaxTokens        int                `json:"maxTokens"`
			} `json:"models"`
		} `json:"providers"`
	}
	if err := json.Unmarshal(data, &doc); err != nil {
		t.Fatal(err)
	}
	models := doc.Providers[providerName].Models
	if len(models) != 3 || doc.Providers[providerName].BaseURL != "http://gateway/v1" {
		t.Fatalf("models.json = %s", data)
	}
	sol, _ := model.Find("gpt-6.2-sol")
	if got := models[0]; got.ContextWindow != sol.ContextTokens() || got.MaxTokens != sol.OutputTokens() || strings.Join(got.Input, ",") != "text,image" {
		t.Errorf("gpt-6.2-sol entry = %+v", got)
	}
	if got := models[1]; got.MaxTokens == 0 || len(got.Input) != 0 {
		t.Errorf("glm-5.4 entry = %+v, want catalog limits and pi's text-only default", got)
	}
	if got := models[2]; got.ContextWindow != 0 || got.MaxTokens != 0 || got.Reasoning {
		t.Errorf("unknown model entry = %+v, want pi defaults", got)
	}

	for i, want := range []map[string]string{
		{"low": "low", "medium": "medium", "high": "high", "xhigh": "xhigh", "max": "max"},
		{"low": "low", "high": "high", "max": "max"},
	} {
		got := models[i]
		if !got.Reasoning || len(got.ThinkingLevelMap) != 7 {
			t.Fatalf("%s thinking = %v %v, want reasoning with every pi level mapped", got.ID, got.Reasoning, got.ThinkingLevelMap)
		}
		for level, value := range got.ThinkingLevelMap {
			if value == nil && want[level] != "" || value != nil && *value != want[level] {
				t.Errorf("%s thinking level %s = %v, want %q", got.ID, level, value, want[level])
			}
		}
	}
}

func TestBuildEnvDisablesBackgroundNetworkWithoutDuplicatingOverrides(t *testing.T) {
	parent := []string{"KEEP=yes", "PI_CODING_AGENT_DIR=/native", "PI_OFFLINE=0", "PI_SKIP_VERSION_CHECK=0", "PI_TELEMETRY=1"}
	for _, dir := range []string{"", "/gateway"} {
		env := BuildEnv(parent, dir)
		values := map[string]string{}
		for _, entry := range env {
			key, value, _ := strings.Cut(entry, "=")
			if _, exists := values[key]; exists {
				t.Fatalf("duplicate environment key %s", key)
			}
			values[key] = value
		}
		wantDir := dir
		if wantDir == "" {
			wantDir = "/native"
		}
		for key, want := range map[string]string{"KEEP": "yes", "PI_CODING_AGENT_DIR": wantDir, "PI_OFFLINE": "1", "PI_SKIP_VERSION_CHECK": "1", "PI_TELEMETRY": "0"} {
			if values[key] != want {
				t.Fatalf("%s = %q, want %q", key, values[key], want)
			}
		}
	}
}

func TestConfigDirUsesWingmanHome(t *testing.T) {
	home := testenv.WingmanHome(t)

	got, err := ConfigDir()
	if err != nil {
		t.Fatal(err)
	}
	want := filepath.Join(home, "pi")
	if got != want {
		t.Fatalf("ConfigDir() = %q, want %q", got, want)
	}
	if info, err := os.Stat(want); err != nil || !info.IsDir() {
		t.Fatalf("ConfigDir() did not create %q: %v", want, err)
	}
}

func TestNativeSessionsDirUsesPiConfigDirectory(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("PI_CODING_AGENT_DIR", dir)

	want := filepath.Join(dir, "sessions")
	if got := NativeSessionsDir(); got != want {
		t.Fatalf("NativeSessionsDir() = %q, want %q", got, want)
	}
}

func TestNativeSessionsDirDefaultsUnderHome(t *testing.T) {
	home := testenv.UserHome(t)
	t.Setenv("PI_CODING_AGENT_DIR", "")

	want := filepath.Join(home, ".pi", "agent", "sessions")
	if got := NativeSessionsDir(); got != want {
		t.Fatalf("NativeSessionsDir() = %q, want %q", got, want)
	}
}
