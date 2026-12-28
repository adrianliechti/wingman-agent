package claude

import (
	"context"
	"encoding/json"
	"slices"
	"testing"

	"github.com/adrianliechti/wingman-agent/pkg/acp"
)

func TestSpeedOptionMergesLaunchSettingsAndTracksSelectedModel(t *testing.T) {
	const original = `{"disableAllHooks":true,"env":{"DISABLE_TELEMETRY":"1"}}`
	a := New(Options{Model: "plain", Args: []string{"--settings", original}})
	a.modelsLoaded = true
	a.models = []ModelEntry{
		{ID: "plain", Name: "Plain"},
		{ID: "supported", Name: "Supported", SupportsFastMode: true},
	}
	initial := []acp.InitialSessionConfigOption{
		{ConfigId: modelConfigID, ValueId: new(acp.SessionConfigValueId("supported"))},
		{ConfigId: "fast", Boolean: new(true)},
	}
	r, err := a.NewSession(t.Context(), acp.NewSessionRequest{Cwd: t.TempDir(), ConfigOptions: initial})
	if err != nil {
		t.Fatal(err)
	}
	fast := func(o acp.SessionConfigOption) bool { return o.ID() == "fast" }
	i := slices.IndexFunc(r.ConfigOptions, fast)
	if i == -1 || r.ConfigOptions[i].Boolean == nil || !r.ConfigOptions[i].Boolean.CurrentValue || *r.ConfigOptions[i].Boolean.Category != acp.SessionConfigOptionCategorySpeed {
		t.Fatalf("speed option = %+v", r.ConfigOptions)
	}
	s := a.lookup(r.SessionId)
	args := s.cliArgsLocked()
	j := slices.Index(args, "--settings")
	var settings struct {
		FastMode        bool
		DisableAllHooks bool
		Env             map[string]string
	}
	if j < 0 || j+1 >= len(args) || slices.Contains(args[j+1:], "--settings") ||
		json.Unmarshal([]byte(args[j+1]), &settings) != nil || !settings.FastMode || !settings.DisableAllHooks ||
		settings.Env["DISABLE_TELEMETRY"] != "1" || a.args[1] != original {
		t.Fatalf("unexpected merged settings: %v", args)
	}
	changed, err := s.setConfig(a.models, acp.SetSessionConfigOptionRequest{ValueId: &acp.SetSessionConfigOptionValueId{ConfigId: modelConfigID, Value: "plain"}})
	if err != nil || s.fastMode != nil || slices.ContainsFunc(changed.ConfigOptions, fast) {
		t.Fatalf("after changing models: %+v, %v", changed, err)
	}
	if canConfigureFastMode([]string{"--settings", "settings.json"}) {
		t.Fatal("file settings would be overwritten")
	}
}

func TestNormalizeSessionConfig(t *testing.T) {
	models := []ModelEntry{{
		ID: "claude-sonnet", Name: "Sonnet", ResolvedModel: "claude-sonnet-4-5",
		EffortLevels: []string{"low", "high"},
	}}

	model, effort := normalizeSessionConfig(models, "Sonnet", "maximum")
	if model != "claude-sonnet" || effort != "default" {
		t.Fatalf("normalizeSessionConfig() = %q, %q", model, effort)
	}

	model, effort = normalizeSessionConfig(models, "claude-sonnet", "high")
	if model != "claude-sonnet" || effort != "high" {
		t.Fatalf("normalizeSessionConfig() = %q, %q", model, effort)
	}
}

func TestHaiku55SessionConfig(t *testing.T) {
	levels := []string{"low", "medium", "high", "xhigh", "max"}
	models := modelsFromCLI([]cliModel{{
		Value: "haiku", DisplayName: "Haiku", ResolvedModel: "claude-haiku-5-5",
		SupportsEffort: true, SupportedEffortLevels: levels,
	}})
	for _, effort := range levels {
		t.Run(effort, func(t *testing.T) {
			a := New(Options{Model: "claude-haiku-5-5", Effort: effort})
			a.models, a.modelsLoaded = models, true
			response, err := a.NewSession(context.Background(), acp.NewSessionRequest{Cwd: t.TempDir()})
			if err != nil {
				t.Fatal(err)
			}
			args := a.lookup(response.SessionId).cliArgsLocked()
			for flag, want := range map[string]string{"--model": "haiku", "--effort": effort} {
				i := slices.Index(args, flag)
				if i < 0 || i+1 >= len(args) || args[i+1] != want {
					t.Fatalf("CLI args = %v, want %s %s", args, flag, want)
				}
			}
			if len(response.ConfigOptions) != 3 || response.ConfigOptions[1].Select.CurrentValue != acp.SessionConfigValueId(effort) || response.ConfigOptions[2].ID() != acp.ModeConfigID {
				t.Fatalf("session config = %+v, want Haiku effort %s and the mode", response.ConfigOptions, effort)
			}
		})
	}
}

func TestConfiguredModelDoesNotChangeGeneration(t *testing.T) {
	for _, model := range []string{"claude-sonnet-4-6", "claude-sonnet-6", "claude-sonnet-5-20260901", "claude-sonnet-5[1m]"} {
		t.Run(model, func(t *testing.T) {
			a := New(Options{Model: model})
			a.models = []ModelEntry{{ID: "sonnet", Name: "Sonnet", ResolvedModel: "claude-sonnet-5"}}
			a.modelsLoaded = true
			response, err := a.NewSession(context.Background(), acp.NewSessionRequest{Cwd: t.TempDir()})
			if err != nil {
				t.Fatal(err)
			}
			s := a.lookup(response.SessionId)
			args := s.cliArgsLocked()
			i := slices.Index(args, "--model")
			if i < 0 || args[i+1] != model {
				t.Fatalf("model %q produced CLI args %v", model, args)
			}
			if got := resolveResumedModel(a.models, model); got != nil {
				t.Fatalf("resumed model mapped to %+v", got)
			}
			if response.ConfigOptions[0].Select.CurrentValue != acp.SessionConfigValueId(model) {
				t.Fatalf("current model = %q", response.ConfigOptions[0].Select.CurrentValue)
			}
		})
	}
}

func TestModelPickerRejectsDifferentGeneration(t *testing.T) {
	a := New(Options{Model: "sonnet"})
	a.models = []ModelEntry{{ID: "sonnet", Name: "Sonnet", ResolvedModel: "claude-sonnet-5"}}
	a.modelsLoaded = true
	response, err := a.NewSession(context.Background(), acp.NewSessionRequest{Cwd: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	_, err = a.SetSessionConfigOption(context.Background(), acp.SetSessionConfigOptionRequest{ValueId: &acp.SetSessionConfigOptionValueId{
		SessionId: response.SessionId, ConfigId: modelConfigID, Value: "claude-sonnet-4-6",
	}})
	if err == nil {
		t.Fatal("picker accepted a different generation as sonnet")
	}
	if a.lookup(response.SessionId).modelID != "sonnet" {
		t.Fatal("rejected selection changed the session model")
	}
}

func TestDefaultModelDescriptionShowsResolvedModel(t *testing.T) {
	models := []ModelEntry{
		{ID: "default", Name: "Default", Description: "Recommended", ResolvedModel: "claude-sonnet-5"},
		{ID: "sonnet", Name: "Claude Sonnet 5", ResolvedModel: "claude-sonnet-5"},
	}
	option := modelConfigOption(models, "default")
	entries := *option.Select.Options.Ungrouped
	if entries[0].Description == nil || *entries[0].Description != "Claude Sonnet 5" {
		t.Fatalf("default description = %v", entries[0].Description)
	}

	models[1].ResolvedModel = "other"
	option = modelConfigOption(models, "default")
	entries = *option.Select.Options.Ungrouped
	if entries[0].Description == nil || *entries[0].Description != "claude-sonnet-5" {
		t.Fatalf("fallback description = %v", entries[0].Description)
	}
}

// modeOption returns the mode select among a session's config options.
func modeOption(options []acp.SessionConfigOption) *acp.SessionConfigOptionSelect {
	for _, option := range options {
		if option.ID() == acp.ModeConfigID {
			return option.Select
		}
	}
	return nil
}

// currentMode returns the mode a session's config options report, or "".
func currentMode(options []acp.SessionConfigOption) string {
	if mode := modeOption(options); mode != nil {
		return string(mode.CurrentValue)
	}
	return ""
}

// modeValues returns the modes a session's config options offer.
func modeValues(options []acp.SessionConfigOption) []string {
	mode := modeOption(options)
	if mode == nil {
		return nil
	}
	var ids []string
	for _, value := range acp.ConfigValues(mode.Options) {
		ids = append(ids, string(value.Value))
	}
	return ids
}

func TestSessionModesExposeNormalizedModes(t *testing.T) {
	options := []acp.SessionConfigOption{modeConfigOption("", true)}
	if got := currentMode(options); got != "agent" {
		t.Fatalf("current mode = %q, want agent", got)
	}
	if got := modeValues(options); !slices.Equal(got, []string{"agent", "plan", "unattended"}) {
		t.Fatalf("available modes = %v, want agent, plan, unattended", got)
	}
	if got := modeValues([]acp.SessionConfigOption{modeConfigOption("", false)}); !slices.Equal(got, []string{"agent", "plan"}) {
		t.Fatalf("modes without bypass = %v, want agent, plan", got)
	}
}

// The mode select comes last, after the model's own options.
func TestModeIsTheLastConfigOption(t *testing.T) {
	models := []ModelEntry{{ID: "sonnet", Name: "Sonnet", EffortLevels: []string{"low", "high"}}}
	options := buildConfigOptions(models, "sonnet", "high", planModeID, true)
	if len(options) != 3 || options[2].ID() != acp.ModeConfigID || currentMode(options) != planModeID {
		t.Fatalf("config options = %+v, want model, effort and mode %s", options, planModeID)
	}
}

func TestModesMapToClaudePermissionModes(t *testing.T) {
	s := New(Options{}).newSession("session", "/workspace", "default", "default", nil)
	for _, test := range []struct{ mode, permission string }{
		{"agent", "auto"},
		{"plan", "plan"},
		{"unattended", "bypassPermissions"},
	} {
		s.mode = test.mode
		args := s.cliArgsLocked()
		index := slices.Index(args, "--permission-mode")
		if index < 0 || index+1 >= len(args) || args[index+1] != test.permission {
			t.Errorf("%s args = %v, want --permission-mode %s", test.mode, args, test.permission)
		}
	}
}
