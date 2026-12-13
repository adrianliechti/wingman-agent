package antigravity

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/adrianliechti/wingman-agent/pkg/external"
	"github.com/adrianliechti/wingman-agent/pkg/layout"
	"github.com/adrianliechti/wingman-agent/pkg/model"
)

const appDataDir = "antigravity-cli"

func BinPath() string {
	return external.LookupPath("antigravity", "agy")
}

// ConfigDir returns a wingman-owned replacement for ~/.gemini, so the gateway
// keeps out of the user's own Antigravity login and settings.
func ConfigDir() (string, error) {
	dir, err := layout.WingmanPath("antigravity")
	if err != nil {
		return "", err
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return "", err
	}
	return dir, nil
}

func BuildArgs(dir string, cfg *AntigravityConfig, args []string) []string {
	out := []string{"--gemini_dir", dir, "--app_data_dir", appDataDir}

	// Subcommands are positional.
	if cfg.Model != "" && !hasModelFlag(args) && (len(args) == 0 || strings.HasPrefix(args[0], "-")) {
		out = append(out, "--model", cfg.Model)
	}

	return append(out, args...)
}

func hasModelFlag(args []string) bool {
	for _, arg := range args {
		name, _, _ := strings.Cut(strings.TrimLeft(arg, "-"), "=")
		if strings.HasPrefix(arg, "-") && name == "model" {
			return true
		}
	}
	return false
}

// Gateway mode, unlike a Gemini base URL, lists only these models, also over ACP,
// and sends side requests to them instead of a fixed Flash-Lite model.
func BuildEnv(parent []string, cfg *AntigravityConfig) []string {
	vars := map[string]string{
		"AGY_LLM_GATEWAY_URL":     cfg.BaseURL,
		"AGY_LLM_GATEWAY_API_KEY": cfg.AuthToken,
		"AGY_LLM_GATEWAY_MODELS":  gatewayModels(cfg.Models),

		"AGY_CLI_DISABLE_AUTO_UPDATE": "1",
	}

	return external.MergeEnv(parent, vars, "AGY_ADC_AUTH", "GEMINI_API_KEY", "GOOGLE_GEMINI_BASE_URL", "AGY_LLM_GATEWAY_HEADERS", "AGY_LLM_GATEWAY_EXTRA_MODELS")
}

// Antigravity strips the level suffix, and a bare ID picks its first, default entry.
func gatewayModels(models []model.Model) string {
	var ids []string

	for _, m := range models {
		efforts := slices.DeleteFunc(slices.Clone(m.Efforts), func(e string) bool {
			return e == m.Effort || !slices.Contains([]string{"low", "medium", "high", "xhigh", "max"}, e)
		})

		if slices.Contains(m.Efforts, m.Effort) {
			efforts = append([]string{m.Effort}, efforts...)
		}

		if len(efforts) == 0 {
			ids = append(ids, m.ID)
		}

		for _, e := range efforts {
			ids = append(ids, m.ID+"-"+e)
		}
	}

	return strings.Join(ids, ",")
}

// WriteSettings turns off telemetry and keeps state Antigravity stores itself,
// such as trusted workspaces and the theme.
func WriteSettings(dir string) error {
	path := filepath.Join(dir, appDataDir, "settings.json")

	settings := map[string]any{}

	if data, err := os.ReadFile(path); err == nil {
		if err := json.Unmarshal(data, &settings); err != nil {
			return fmt.Errorf("parse %s: %w", path, err)
		}
	} else if !errors.Is(err, fs.ErrNotExist) {
		return err
	}

	// Earlier versions pointed Antigravity at the gateway with these.
	delete(settings, "modelProvider")
	delete(settings, "customModelsConfig")

	settings["enableTelemetry"] = false

	data, err := json.MarshalIndent(settings, "", "  ")
	if err != nil {
		return err
	}

	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}

	tmp, err := os.CreateTemp(filepath.Dir(path), "settings-*.json")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name())

	if _, err := tmp.Write(data); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}

	return os.Rename(tmp.Name(), path)
}

func Run(ctx context.Context, args []string, options *Options) error {
	options = external.WithDefaults(options)

	if options.Path == "" {
		options.Path = BinPath()
	}

	cfg, err := NewConfig(ctx, options)
	if err != nil {
		return err
	}

	dir, err := ConfigDir()
	if err != nil {
		return err
	}

	if err := WriteSettings(dir); err != nil {
		return err
	}

	return external.Run(ctx, options.Path, BuildArgs(dir, cfg, args), BuildEnv(options.Env, cfg))
}
