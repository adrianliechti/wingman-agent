package opencode

import (
	"context"
	"encoding/json"
	"os"
	"strings"

	"github.com/adrianliechti/wingman-agent/pkg/external"
	"github.com/adrianliechti/wingman-agent/pkg/model"
)

type Options = external.Options

func NewConfig(ctx context.Context, options *Options) (string, error) {
	options = external.WithDefaults(options)

	available, err := external.AvailableModels(ctx, options)

	if err != nil {
		return "", err
	}

	var mainModel string
	var smallModel string

	models := make(map[string]any)

	for _, m := range external.LauncherModels(available) {
		models[m.ID] = map[string]any{
			"name": m.Name,

			"limit": map[string]any{
				"context": m.ContextTokens(),
				"output":  m.OutputTokens(),
			},
		}

		if m.Class == model.ClassSmall {
			if smallModel == "" {
				smallModel = m.ID
			}
		} else {
			if mainModel == "" {
				mainModel = m.ID
			}
		}
	}

	if mainModel == "" {
		mainModel = smallModel
	}

	if smallModel == "" {
		smallModel = mainModel
	}

	url := strings.TrimRight(options.WingmanURL, "/") + "/v1"

	cfg := map[string]any{
		"$schema": "https://opencode.ai/config.json",

		"model":       "wingman/" + mainModel,
		"small_model": "wingman/" + smallModel,

		"enabled_providers": []string{"wingman"},

		"autoupdate": false,
		"share":      "disabled",
		"snapshot":   false,

		"provider": map[string]any{
			"wingman": map[string]any{
				"npm": "@ai-sdk/openai-compatible",

				"name": "Wingman",

				"options": map[string]any{
					"baseURL": url,
					"apiKey":  options.WingmanToken,
				},

				"models": models,
			},
		},
	}

	data, _ := json.Marshal(cfg)

	return string(data), nil
}

// ACPEnv adapts the final permission rules from OPENCODE_PERMISSION.
// The last matching rule wins. Keep the order of other rules, including
// wildcard and path rules, when replacing the built-in browser rule.
func ACPEnv() map[string]string {
	permissions := os.Getenv("OPENCODE_PERMISSION")
	var rules []string
	if permissions != "" {
		dec := json.NewDecoder(strings.NewReader(permissions))
		if first, err := dec.Token(); err != nil || first != json.Delim('{') || !json.Valid([]byte(permissions)) {
			return nil // leave unrecognized settings to the CLI
		}
		for dec.More() {
			key, _ := dec.Token()
			var value json.RawMessage
			_ = dec.Decode(&value)
			if key != "browser" {
				name, _ := json.Marshal(key)
				rules = append(rules, string(name)+":"+string(value))
			}
		}
	}
	rules = append(rules, `"browser":"deny"`)
	return map[string]string{"OPENCODE_PERMISSION": "{" + strings.Join(rules, ",") + "}"}
}
