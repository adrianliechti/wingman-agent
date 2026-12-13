package pi

import (
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"

	"github.com/adrianliechti/wingman-agent/pkg/external"
	"github.com/adrianliechti/wingman-agent/pkg/layout"
	"github.com/adrianliechti/wingman-agent/pkg/model"
)

const providerName = "wingman"

func BinPath() string {
	return external.LookupPath("pi", "pi")
}

// ConfigDir returns a stable, wingman-owned pi config directory (PI_CODING_AGENT_DIR).
// Unlike the launcher's ephemeral temp dir, this persists so pi sessions written
// under <dir>/sessions survive across runs and can be listed/loaded.
func ConfigDir() (string, error) {
	dir, err := layout.WingmanPath("pi")
	if err != nil {
		return "", err
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return "", err
	}
	return dir, nil
}

func SessionsDir(configDir string) string {
	return filepath.Join(configDir, "sessions")
}

// NativeSessionsDir returns the session directory used by an ordinary pi
// installation, respecting PI_CODING_AGENT_DIR when it is configured.
func NativeSessionsDir() string {
	dir := os.Getenv("PI_CODING_AGENT_DIR")
	if dir == "" {
		home, err := os.UserHomeDir()
		if err != nil {
			return ""
		}
		dir = filepath.Join(home, ".pi", "agent")
	}
	return SessionsDir(dir)
}

func Run(ctx context.Context, args []string, options *Options) error {
	if options == nil {
		options = new(Options)
	}

	if options.Path == "" {
		options.Path = BinPath()
	}

	if options.Env == nil {
		options.Env = os.Environ()
	}

	cfg, err := NewConfig(ctx, options)

	if err != nil {
		return err
	}

	dir, err := os.MkdirTemp("", "pi-config-*")

	if err != nil {
		return err
	}

	defer os.RemoveAll(dir)

	if err := WriteModels(dir, cfg); err != nil {
		return err
	}

	args = append(BuildArgs(cfg), args...)

	cmd := exec.CommandContext(ctx, options.Path, args...)
	cmd.Env = BuildEnv(options.Env, dir)

	cmd.Stdin = os.Stdin
	cmd.Stdout = os.Stdout
	cmd.Stderr = os.Stderr

	return cmd.Run()
}

func BuildEnv(parent []string, dir string) []string {
	vars := map[string]string{
		"PI_OFFLINE":            "1",
		"PI_SKIP_VERSION_CHECK": "1",
		"PI_TELEMETRY":          "0",
	}
	// Native launches retain their own credentials and session directory.
	if dir != "" {
		vars["PI_CODING_AGENT_DIR"] = dir
	}
	return external.MergeEnv(parent, vars)
}

func BuildArgs(cfg *PiConfig) []string {
	args := []string{"--provider", providerName}

	if cfg.Model != "" {
		args = append(args, "--model", cfg.Model)
	}

	return args
}

func WriteModels(dir string, cfg *PiConfig) error {
	// Omitted fields fall back to pi's defaults of a 128K window and 16K output.
	type piModel struct {
		ID               string             `json:"id"`
		Name             string             `json:"name,omitempty"`
		Reasoning        bool               `json:"reasoning,omitempty"`
		ThinkingLevelMap map[string]*string `json:"thinkingLevelMap,omitempty"`
		Input            []string           `json:"input,omitempty"`
		ContextWindow    int                `json:"contextWindow,omitempty"`
		MaxTokens        int                `json:"maxTokens,omitempty"`
	}

	type provider struct {
		BaseURL string    `json:"baseUrl"`
		API     string    `json:"api"`
		APIKey  string    `json:"apiKey"`
		Models  []piModel `json:"models"`
	}

	models := make([]piModel, 0, len(cfg.Models))

	for _, id := range cfg.Models {
		entry := piModel{ID: id}
		if m, ok := model.Find(id); ok {
			entry.Name = m.Name
			entry.ContextWindow = m.ContextTokens()
			entry.MaxTokens = m.OutputTokens()
			if len(m.Efforts) > 0 {
				entry.Reasoning = true
				entry.ThinkingLevelMap = thinkingLevelMap(m.Efforts)
			}
			if external.IsAnthropic(id) || external.IsOpenAI(id) || external.IsGoogle(id) {
				entry.Input = []string{"text", "image"}
			}
		}
		models = append(models, entry)
	}

	doc := map[string]any{
		"providers": map[string]any{
			providerName: provider{
				BaseURL: strings.TrimRight(cfg.BaseURL, "/") + "/v1",
				API:     "openai-completions",
				APIKey:  cfg.AuthToken,
				Models:  models,
			},
		},
	}

	data, err := json.MarshalIndent(doc, "", "  ")

	if err != nil {
		return err
	}

	return os.WriteFile(filepath.Join(dir, "models.json"), data, 0600)
}

// thinkingLevelMap offers pi's levels the model supports; null hides the rest.
func thinkingLevelMap(efforts []string) map[string]*string {
	levels := make(map[string]*string)
	for _, level := range []string{"off", "minimal", "low", "medium", "high", "xhigh", "max"} {
		effort := level
		if level == "off" {
			effort = "none"
		}
		if slices.Contains(efforts, effort) {
			levels[level] = &effort
		} else {
			levels[level] = nil
		}
	}
	return levels
}
