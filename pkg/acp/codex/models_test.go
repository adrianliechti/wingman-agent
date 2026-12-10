package codex

import (
	"testing"

	"github.com/adrianliechti/wingman-agent/pkg/acp"
)

func TestNormalizeSessionConfig(t *testing.T) {
	models := []modelEntry{
		{ID: "gpt-default", Default: true, EffortLevels: []string{"low", "high"}},
		{ID: "gpt-other", EffortLevels: []string{"medium"}},
	}

	model, effort := normalizeSessionConfig(models, "default", "maximum")
	if model != "gpt-default" || effort != "default" {
		t.Fatalf("normalizeSessionConfig() = %q, %q", model, effort)
	}

	model, effort = normalizeSessionConfig(models, "gpt-other", "medium")
	if model != "gpt-other" || effort != "medium" {
		t.Fatalf("normalizeSessionConfig() = %q, %q", model, effort)
	}
}

func TestSessionModesExposeNormalizedPolicies(t *testing.T) {
	option := modeConfigOption("").Select
	if option == nil || option.ConfigId != acp.ModeConfigID || option.CurrentValue != "agent" {
		t.Fatalf("mode option = %#v, want the mode select at agent", option)
	}
	modes := acp.ConfigValues(option.Options)
	if len(modes) != 3 || modes[0].Value != "agent" || modes[1].Value != "plan" || modes[2].Value != "unattended" {
		t.Fatalf("available modes = %#v, want agent, plan, unattended", modes)
	}
	// The mode select comes last, where clients look for it.
	if options := buildConfigOptions(nil, "default", "default", defaultCollaborationMode, "plan"); len(options) == 0 || options[len(options)-1].Select == nil || options[len(options)-1].Select.ConfigId != acp.ModeConfigID || options[len(options)-1].Select.CurrentValue != "plan" {
		t.Fatalf("config options = %#v, want the mode select last at plan", options)
	}
	if mode := modeFor("plan"); mode.approvalPolicy != "on-request" || mode.sandboxPolicy.(map[string]any)["type"] != "readOnly" {
		t.Fatalf("plan policy = %#v", mode)
	}
	if mode := modeFor("unattended"); mode.approvalPolicy != "never" || mode.sandboxPolicy.(map[string]any)["type"] != "dangerFullAccess" {
		t.Fatalf("unattended policy = %#v", mode)
	}
}

func TestFormatModelDisplayName(t *testing.T) {
	for in, want := range map[string]string{
		"gpt-6-astra": "6 Astra", "GPT-5.6-Sol": "5.6 Sol", "gpt-5.5": "5.5",
		"GPT-6.1-Sol":         "6.1 Sol",
		"gpt-5.3-codex-spark": "5.3 Codex Spark", "gpt-5.3/codex-spark": "5.3 Codex Spark", "gpt-oss-120B": "Oss 120B",
		"Claude Opus": "Claude Opus", "custom-provider/model-v2": "custom-provider/model-v2", "o3-mini": "o3-mini",
	} {
		if got := formatModelDisplayName(in); got != want {
			t.Errorf("formatModelDisplayName(%q) = %q, want %q", in, got, want)
		}
	}
	models := modelsFromCodex([]codexModel{{ID: "gpt-6-astra", DisplayName: "GPT-6-Astra"}, {ID: "custom", DisplayName: ""}})
	if models[0].ID != "gpt-6-astra" || models[0].Name != "6 Astra" || models[1].Name != "custom" {
		t.Fatalf("models = %#v", models)
	}
	option := modelConfigOption(models, "gpt-5.5-uncataloged")
	if first := (*option.Select.Options.Ungrouped)[0]; first.Value != "gpt-5.5-uncataloged" || first.Name != "5.5 Uncataloged" {
		t.Fatalf("uncataloged option = %#v", first)
	}
}
