package agent

import (
	"context"
	"slices"
	"testing"

	"github.com/adrianliechti/wingman-agent/pkg/model"
)

func upstreamAgent(ids ...string) *Agent {
	models := make(map[string]bool, len(ids))
	for _, id := range ids {
		models[id] = true
	}
	return &Agent{
		upstreamModels: models,
		sessions:       map[string]*sessionState{},
	}
}

func roleModelID(t *testing.T, a *Agent, s *sessionState, role string) string {
	t.Helper()
	option, ok := a.roleModel(s, role)
	if !ok {
		t.Fatalf("role %q did not resolve", role)
	}
	return option.ID
}

func TestModelPickerOrdersByGenerationThenTierAndSelectsMediumDefault(t *testing.T) {
	want := []string{
		"gpt-6.3-astra", "openai/gpt-6.2-astra", "gpt-6.2-sol", "gpt-6.1-sol", "gpt-6.1-terra", "gpt-6-astra", "gpt-6-luna",
		"claude-opus-5-5", "claude-sonnet-5-5", "claude-haiku-5-5",
	}
	a := upstreamAgent(want...)
	options, current := a.Models("")
	var ids []string
	for _, option := range options {
		ids = append(ids, option.ID)
	}
	if !slices.Equal(ids, want) || current != "gpt-6.2-sol" {
		t.Fatalf("picker models = %v, selected = %q; want %v, selected GPT 6.2 Sol", ids, current, want)
	}
}

func TestModelSelectionByRole(t *testing.T) {
	a := upstreamAgent("claude-sonnet-5", "claude-opus-4-8", "claude-haiku-4-5", "claude-fable-5")
	s := &sessionState{}
	for _, mode := range []sessionMode{modeAgent, modePlan} {
		s.setMode(mode)
		for _, role := range []string{"", "default", "main"} {
			if got := roleModelID(t, a, s, role); got != "claude-sonnet-5" {
				t.Fatalf("%s/%s model = %q", mode, role, got)
			}
		}
		for role, want := range map[string]string{
			"complex": "claude-fable-5", "plan": "claude-fable-5", "utility": "claude-haiku-4-5",
		} {
			if got := roleModelID(t, a, s, role); got != want {
				t.Fatalf("%s/%s model = %q, want %q", mode, role, got, want)
			}
		}
	}
}

func TestUtilityPrefersHaiku55(t *testing.T) {
	a := upstreamAgent("claude-sonnet-5-5", "claude-haiku-4-5", "anthropic/claude-haiku-5-5")
	if got := roleModelID(t, a, nil, "utility"); got != "anthropic/claude-haiku-5-5" {
		t.Fatalf("utility model = %q, want anthropic/claude-haiku-5-5", got)
	}
}

func TestExplicitSelectionDrivesDelegationFamily(t *testing.T) {
	a := upstreamAgent("claude-sonnet-5", "claude-opus-4-8", "claude-haiku-4-5", "gpt-6-sol", "gpt-6-astra", "gpt-6-luna")
	a.modelID = "gpt-6-sol"
	s := &sessionState{}
	s.setMode(modePlan)
	for role, want := range map[string]string{
		"default": "gpt-6-sol", "complex": "gpt-6-astra", "utility": "gpt-6-luna",
	} {
		if got := roleModelID(t, a, s, role); got != want {
			t.Fatalf("%s model = %q, want %q", role, got, want)
		}
	}
	s.modelID = "claude-fable-5"
	a.upstreamModels["claude-fable-5"] = true
	if got := roleModelID(t, a, s, "complex"); got != "claude-fable-5" {
		t.Fatalf("complex replaced selected large model: %q", got)
	}
}

func TestModelSelectionCrossFamilyFallback(t *testing.T) {
	// Claude family with no small model: utility falls back to another family.
	a := upstreamAgent("claude-sonnet-5", "gpt-5.6-luna")
	if got := roleModelID(t, a, nil, "utility"); got != "gpt-5.6-luna" {
		t.Fatalf("utility model = %q, want gpt-5.6-luna", got)
	}

	// GPT-only gateways anchor every role in the gpt family.
	for _, tc := range []struct {
		available []string
		main      string
		complex   string
		utility   string
	}{
		{[]string{"gpt-5.6-sol", "gpt-5.6-terra", "gpt-5.6-luna"}, "gpt-5.6-terra", "gpt-5.6-sol", "gpt-5.6-luna"},
		{[]string{"gpt-6.2-sol", "gpt-6.2-astra", "openai/gpt-6.3-astra", "gpt-6-luna"}, "gpt-6.2-sol", "openai/gpt-6.3-astra", "gpt-6-luna"},
		{[]string{"gpt-6.1-sol", "gpt-6-astra", "gpt-6.2-sol", "gpt-6.2-astra", "gpt-6-luna"}, "gpt-6.2-sol", "gpt-6.2-astra", "gpt-6-luna"},
		{[]string{"gpt-6-astra", "gpt-6.1-sol", "gpt-6.1-terra", "gpt-6-sol", "gpt-6-luna"}, "gpt-6.1-sol", "gpt-6-astra", "gpt-6-luna"},
		{[]string{"gpt-6-astra", "gpt-6.1-terra", "gpt-6-sol", "gpt-6-luna"}, "gpt-6.1-terra", "gpt-6-astra", "gpt-6-luna"},
		{[]string{"gpt-6-astra", "gpt-6-sol", "gpt-6-luna"}, "gpt-6-sol", "gpt-6-astra", "gpt-6-luna"},
	} {
		g := upstreamAgent(tc.available...)
		s := &sessionState{}
		for _, mode := range []sessionMode{modeAgent, modePlan} {
			s.setMode(mode)
			for role, want := range map[string]string{"default": tc.main, "complex": tc.complex, "utility": tc.utility} {
				if got := roleModelID(t, g, s, role); got != want {
					t.Fatalf("%s/%s model = %q, want %q", mode, role, got, want)
				}
			}
		}
	}
}

func TestRoleModelPreservesUtilityDiscoveryAndAvailabilityRules(t *testing.T) {
	a := &Agent{
		sessions: map[string]*sessionState{},
	}
	if _, ok := a.RoleModel("utility"); ok {
		t.Fatal("utility role guessed a model before discovery")
	}
	if got := roleModelID(t, a, nil, ""); got != "gpt-6.2-sol" {
		t.Fatalf("main model before discovery = %q", got)
	}

	a.utilityModel = "configured-utility"
	if got := roleModelID(t, a, nil, "utility"); got != "configured-utility" {
		t.Fatalf("configured utility model = %q", got)
	}
	a.modelID = "qwen3.8:27b-mlx"
	if got := roleModelID(t, a, nil, ""); got != "qwen3.8:27b-mlx" {
		t.Fatalf("configured main model before discovery = %q", got)
	}

	a.upstreamModels = map[string]bool{"gpt-5.6-luna": true}
	a.modelID = "missing-main"
	if got := roleModelID(t, a, nil, ""); got != "gpt-5.6-luna" {
		t.Fatalf("main availability fallback = %q", got)
	}
	if got := roleModelID(t, a, nil, "utility"); got != "configured-utility" {
		t.Fatalf("utility availability unexpectedly replaced %q", got)
	}
}

func TestModelSelectionAcrossProviderPrefixes(t *testing.T) {
	a := upstreamAgent("gpt-6-astra", "google/gemini-3.7-flash", "gemini-3.1-pro")
	if got := roleModelID(t, a, nil, "main"); got != "google/gemini-3.7-flash" {
		t.Fatalf("main model = %q", got)
	}
	if got := roleModelID(t, a, nil, "complex"); got != "gemini-3.1-pro" {
		t.Fatalf("complex model = %q, want the selected model's family", got)
	}
}

func TestModelSelectionPreservesConfiguredAliases(t *testing.T) {
	for _, tc := range []struct {
		configured string
		advertised []string
		want       string
	}{
		{"gpt-5.6", []string{"openai/gpt-5.6-sol"}, "openai/gpt-5.6-sol"},
		{"MAI-Cyber-Flash", []string{"MAI-Cyber-Flash", "MAI-Cyber-2-Flash"}, "MAI-Cyber-Flash"},
		{"GPT-6-SOL", []string{"openai/gpt-6-sol"}, "openai/gpt-6-sol"},
		{"gpt-6-sol", []string{"gpt-6-sol", "openai/gpt-6-sol"}, "gpt-6-sol"},
		{"qwen4-35b-a3b", []string{"qwen4-35b"}, "qwen4-35b"},
		{"wingman-cyber", []string{"wingman", "wingman/Wingman-Cyber", "wingman-mini"}, "wingman/Wingman-Cyber"},
		{"custom-deployment", []string{"custom-deployment"}, "custom-deployment"},
	} {
		t.Run(tc.configured, func(t *testing.T) {
			a := upstreamAgent(append([]string{"claude-sonnet-5-5"}, tc.advertised...)...)
			a.modelID = tc.configured
			if got := roleModelID(t, a, nil, "main"); got != tc.want {
				t.Fatalf("configured %q resolved to %q, want %q", tc.configured, got, tc.want)
			}
			options, current := a.Models("")
			if current != tc.want || !slices.ContainsFunc(options, func(m model.Model) bool { return m.ID == current }) {
				t.Fatalf("picker lost selected model %q: current=%q options=%+v", tc.want, current, options)
			}
		})
	}
}

func TestSessionAutoEffortOverridesGlobalSetting(t *testing.T) {
	for _, action := range []string{"auto", "switch-model"} {
		t.Run(action, func(t *testing.T) {
			a := upstreamAgent("gpt-6-astra", "gpt-6-sol")
			a.cfg.IsolateSessions = true
			a.modelID = "gpt-6-astra"
			a.effort = "max"
			s := &sessionState{}
			a.sessions["one"] = s
			a.sessions["two"] = &sessionState{}
			wantEffort := "low"
			var err error
			if action == "auto" {
				err = a.SetEffort(context.Background(), "one", "auto")
			} else {
				err = a.SetModel(context.Background(), "one", "gpt-6-sol")
				wantEffort = ""
			}
			if err != nil {
				t.Fatal(err)
			}
			if got, _ := a.Effort("one"); got != "auto" {
				t.Errorf("session effort selector = %q, want auto", got)
			}
			if got := a.effortFor(s); got != wantEffort {
				t.Errorf("effective session effort = %q, want %q", got, wantEffort)
			}
			for _, sid := range []string{"two", ""} {
				if got, _ := a.Effort(sid); got != "max" {
					t.Errorf("unrelated session %q effort = %q, want max", sid, got)
				}
			}
		})
	}
}

func TestEffortDefaultsFollowModelAcrossModes(t *testing.T) {
	for _, id := range []string{"claude-sonnet-5-5", "gpt-6-sol", "gpt-6-astra", "gpt-6.1-terra", "qwen3.8:27b-mlx"} {
		t.Run(id, func(t *testing.T) {
			a := upstreamAgent(id)
			s := &sessionState{}
			m, _ := model.Find(id)
			for _, mode := range []sessionMode{modeAgent, modePlan} {
				s.setMode(mode)
				if got := a.effortFor(s); got != m.Effort {
					t.Fatalf("%s auto effort = %q, want model default %q", mode, got, m.Effort)
				}
			}
			effort := "medium"
			s.effort = &effort
			for _, mode := range []sessionMode{modePlan, modeAgent} {
				s.setMode(mode)
				if got := a.effortFor(s); got != effort {
					t.Fatalf("%s lost explicit effort: %q", mode, got)
				}
			}
		})
	}
}

func TestReasoningOnlyGPTEffortDefaultsAndClampsOverrides(t *testing.T) {
	for _, id := range []string{"gpt-6.2-astra", "gpt-6.2-sol", "~openai/GPT-6.2-SOL:latest", "gpt-6-astra", "gpt-6.1-sol", "~openai/GPT-6.1-SOL:latest"} {
		t.Run(id, func(t *testing.T) {
			a := upstreamAgent(id)
			s := &sessionState{}

			if got := a.effortFor(s); got != "low" {
				t.Fatalf("default effort = %q, want low", got)
			}

			a.effort = "none"
			if got := a.effortFor(s); got != "low" {
				t.Fatalf("effort for unsupported none override = %q, want low", got)
			}
			if current, values := a.Effort(""); current != "low" || !slices.Equal(values, []string{"auto", "low", "medium", "high", "xhigh", "max"}) {
				t.Fatalf("effort selector = %q/%v", current, values)
			}

			if err := a.SetEffort(context.Background(), "", "none"); err == nil {
				t.Fatal("SetEffort accepted unsupported effort none")
			}
		})
	}
}

func TestGPT61TerraPreservesSupportedEfforts(t *testing.T) {
	for _, id := range []string{"gpt-6.1-terra", "~openai/GPT-6.1-TERRA:latest"} {
		t.Run(id, func(t *testing.T) {
			a := upstreamAgent(id)
			current, values := a.Effort("")
			if current != "auto" || !slices.Equal(values, []string{"auto", "none", "low", "medium", "high", "xhigh", "max"}) {
				t.Fatalf("effort selector = %q/%v", current, values)
			}
			for _, effort := range values[1:] {
				if err := a.SetEffort(t.Context(), "", effort); err != nil {
					t.Fatal(err)
				}
				if got := a.effortFor(nil); got != effort {
					t.Fatalf("effort = %q, want %q", got, effort)
				}
			}
		})
	}
}

func TestFable52ModelSelectionAndEfforts(t *testing.T) {
	for _, id := range []string{"claude-fable-5-2", "~anthropic/CLAUDE-FABLE-5-2:latest"} {
		t.Run(id, func(t *testing.T) {
			a := upstreamAgent(id)
			models, current := a.Models("")
			if current != id || len(models) != 1 || models[0].Name != "Claude Fable 5.2" {
				t.Fatalf("model selection = %q/%+v", current, models)
			}
			want := []string{"auto", "low", "medium", "high", "xhigh", "max"}
			if effort, values := a.Effort(""); effort != "auto" || !slices.Equal(values, want) {
				t.Fatalf("effort selector = %q/%v, want auto/%v", effort, values, want)
			}
			if err := a.SetEffort(t.Context(), "", "none"); err == nil {
				t.Fatal("SetEffort accepted none for always-on thinking")
			}
			for _, effort := range want[1:] {
				if err := a.SetEffort(t.Context(), "", effort); err != nil {
					t.Fatal(err)
				}
				if got := a.effortFor(nil); got != effort {
					t.Fatalf("effective effort = %q, want %q", got, effort)
				}
			}
		})
	}
}

func TestGemini4CarbonModelSelectionAndEfforts(t *testing.T) {
	for _, id := range []string{"gemini-4-carbon", "~google/GEMINI-4-CARBON:latest"} {
		t.Run(id, func(t *testing.T) {
			a := upstreamAgent(id)
			models, current := a.Models("")
			if current != id || len(models) != 1 || models[0].Name != "Gemini 4 Carbon" {
				t.Fatalf("model selection = %q/%+v", current, models)
			}
			want := []string{"auto", "low", "medium", "high"}
			if effort, values := a.Effort(""); effort != "auto" || !slices.Equal(values, want) {
				t.Fatalf("effort selector = %q/%v, want auto/%v", effort, values, want)
			}
			// Unset effort sends no thinking level, leaving the API default.
			if got := a.effortFor(nil); got != "" {
				t.Fatalf("default effort = %q, want none sent", got)
			}
			for _, effort := range []string{"none", "xhigh", "max"} {
				if err := a.SetEffort(t.Context(), "", effort); err == nil {
					t.Fatalf("SetEffort accepted unsupported thinking level %q", effort)
				}
			}
			for _, effort := range want[1:] {
				if err := a.SetEffort(t.Context(), "", effort); err != nil {
					t.Fatal(err)
				}
				if got := a.effortFor(nil); got != effort {
					t.Fatalf("effective effort = %q, want %q", got, effort)
				}
			}
		})
	}
}

func TestGemini4NeonHydrogenModelSelectionAndEfforts(t *testing.T) {
	for id, name := range map[string]string{
		"gemini-4-neon":                    "Gemini 4 Neon",
		"~google/GEMINI-4-NEON:latest":     "Gemini 4 Neon",
		"gemini-4-hydrogen":                "Gemini 4 Hydrogen",
		"~google/GEMINI-4-HYDROGEN:latest": "Gemini 4 Hydrogen",
	} {
		t.Run(id, func(t *testing.T) {
			a := upstreamAgent(id)
			models, current := a.Models("")
			if current != id || len(models) != 1 || models[0].Name != name {
				t.Fatalf("model selection = %q/%+v", current, models)
			}
			want := []string{"auto", "low", "medium", "high", "xhigh"}
			if effort, values := a.Effort(""); effort != "auto" || !slices.Equal(values, want) {
				t.Fatalf("effort selector = %q/%v, want auto/%v", effort, values, want)
			}
			// Unset effort sends no thinking level, leaving the API default.
			if got := a.effortFor(nil); got != "" {
				t.Fatalf("default effort = %q, want none sent", got)
			}
			for _, effort := range []string{"none", "max"} {
				if err := a.SetEffort(t.Context(), "", effort); err == nil {
					t.Fatalf("SetEffort accepted unsupported thinking level %q", effort)
				}
			}
			for _, effort := range want[1:] {
				if err := a.SetEffort(t.Context(), "", effort); err != nil {
					t.Fatal(err)
				}
				if got := a.effortFor(nil); got != effort {
					t.Fatalf("effective effort = %q, want %q", got, effort)
				}
			}
		})
	}
}

func TestGemini4CarbonIsPreferredComplexModel(t *testing.T) {
	a := upstreamAgent("gemini-3.8-flash", "gemini-4-argon", "google/gemini-4-carbon", "google/gemini-4-hydrogen")
	if got := roleModelID(t, a, nil, "main"); got != "google/gemini-4-hydrogen" {
		t.Fatalf("main model = %q", got)
	}
	if got := roleModelID(t, a, nil, "complex"); got != "google/gemini-4-carbon" {
		t.Fatalf("complex model = %q, want Carbon ahead of Argon", got)
	}
}

func TestGemini4NeonIsPreferredMainModel(t *testing.T) {
	a := upstreamAgent("gemini-3.8-flash", "google/gemini-4-carbon", "google/gemini-4-hydrogen", "gemini-4-neon")
	if got := roleModelID(t, a, nil, "main"); got != "gemini-4-neon" {
		t.Fatalf("main model = %q, want Neon ahead of Hydrogen", got)
	}
	if got := roleModelID(t, a, nil, "complex"); got != "google/gemini-4-carbon" {
		t.Fatalf("complex model = %q", got)
	}
}

func TestUnavailableSessionModelFallsBackToDefault(t *testing.T) {
	a := upstreamAgent("google/gemini-4-carbon", "google/gemini-4-neon", "thinkingmachines/Inkling-2-Small")
	a.sessions["sid"] = &sessionState{modelID: "retired-session-model"}
	for _, tc := range []struct{ configured, want string }{
		{"inkling-2-small", "thinkingmachines/Inkling-2-Small"},
		{"retired-default", "google/gemini-4-neon"},
	} {
		a.modelID = tc.configured
		if _, got := a.Models("sid"); got != tc.want {
			t.Errorf("fallback with configured model %q = %q, want %q", tc.configured, got, tc.want)
		}
	}
}

func TestConfiguredModelKeepsCatalogDetailsWithEmptyDiscovery(t *testing.T) {
	const id = "thinkingmachines/Inkling-2-Small:latest"
	a := upstreamAgent()
	a.modelID = id
	options, current := a.Models("")
	if len(options) != 1 || current != id {
		t.Fatalf("model selection = %q/%+v", current, options)
	}
	m := options[0]
	if m.ID != id || m.Namespace != "thinkingmachines" || m.Class != model.ClassSmall || m.InputTokens() != 917_504 {
		t.Errorf("configured model lost catalog details: %+v", m)
	}
}

func TestQwen38EffortDefaultsAndClampsOverrides(t *testing.T) {
	a := upstreamAgent("qwen3.8:27b-mlx")
	s := &sessionState{}

	if got := a.effortFor(s); got != "" {
		t.Fatalf("Qwen 3.8 auto effort = %q, want provider default", got)
	}

	a.effort = "max"
	if got := a.effortFor(s); got != "xhigh" {
		t.Fatalf("Qwen 3.8 max effort = %q, want xhigh", got)
	}
	if current, values := a.Effort(""); current != "xhigh" || !slices.Equal(values, []string{"auto", "none", "low", "medium", "xhigh"}) {
		t.Fatalf("Qwen 3.8 effort selector = %q/%v", current, values)
	}

	if err := a.SetEffort(context.Background(), "", "high"); err == nil {
		t.Fatal("SetEffort accepted unsupported Qwen 3.8 effort high")
	}
}

func TestModelAndEffortSelectionSurviveModeSwitches(t *testing.T) {
	a := upstreamAgent("claude-sonnet-5", "claude-opus-4-8", "claude-fable-5")
	s := &sessionState{}
	a.sessions["sid"] = s
	ctx := context.Background()
	for _, mode := range []string{"agent", "plan", "agent"} {
		if err := a.SetMode(ctx, "sid", mode); err != nil {
			t.Fatal(err)
		}
		if err := a.SetModel(ctx, "sid", "claude-fable-5"); err != nil {
			t.Fatal(err)
		}
		if err := a.SetEffort(ctx, "sid", "max"); err != nil {
			t.Fatal(err)
		}
		for _, next := range []string{"agent", "plan"} {
			if err := a.SetMode(ctx, "sid", next); err != nil {
				t.Fatal(err)
			}
			if _, got := a.Models("sid"); got != "claude-fable-5" {
				t.Fatalf("model after %s -> %s = %q", mode, next, got)
			}
			if got, _ := a.Effort("sid"); got != "max" || a.effortFor(s) != "max" {
				t.Fatalf("effort after %s -> %s = %q", mode, next, got)
			}
		}
	}
}

func TestSetModelResetsEffort(t *testing.T) {
	a := upstreamAgent("claude-sonnet-5", "gpt-5.6-terra", "claude-opus-4-8")
	a.modelID = "claude-sonnet-5"
	s := &sessionState{}
	a.sessions["sid"] = s
	ctx := context.Background()

	if err := a.SetEffort(ctx, "sid", "max"); err != nil {
		t.Fatal(err)
	}
	if got, _ := a.Effort("sid"); got != "max" {
		t.Fatalf("effort = %q, want max", got)
	}

	if err := a.SetModel(ctx, "sid", "gpt-5.6-terra"); err != nil {
		t.Fatal(err)
	}
	if got, _ := a.Effort("sid"); got != "auto" {
		t.Fatalf("effort after model switch = %q, want auto (model default)", got)
	}

	// A deliberate model change in Plan also resets the shared effort to auto.
	s.setMode(modePlan)
	if err := a.SetEffort(ctx, "sid", "low"); err != nil {
		t.Fatal(err)
	}
	if err := a.SetModel(ctx, "sid", "claude-opus-4-8"); err != nil {
		t.Fatal(err)
	}
	if got, _ := a.Effort("sid"); got != "auto" {
		t.Fatalf("plan effort after switch = %q, want auto", got)
	}
	if got := a.effortFor(s); got != "" {
		t.Fatalf("auto effort = %q, want provider default", got)
	}
}

func TestSelectingCurrentModelPreservesEffort(t *testing.T) {
	for _, isolate := range []bool{false, true} {
		t.Run(map[bool]string{false: "shared", true: "isolated"}[isolate], func(t *testing.T) {
			a := upstreamAgent("openai/gpt-6-sol", "gpt-6-astra")
			a.cfg.IsolateSessions = isolate
			a.modelID, a.effort = "gpt-6-sol", "high"
			s := &sessionState{}
			a.sessions["sid"] = s
			for _, id := range []string{"gpt-6-sol", "openai/gpt-6-sol", "GPT-6-SOL"} {
				if err := a.SetModel(t.Context(), "sid", id); err != nil {
					t.Fatal(err)
				}
				if got, _ := a.Effort("sid"); got != "high" {
					t.Fatalf("reselecting %s changed effort to %s", id, got)
				}
			}
		})
	}
}

func TestSelectingSessionModelPreservesInheritedEffortWhileUpdatingDefaults(t *testing.T) {
	a := upstreamAgent("gpt-6-sol", "gpt-6-astra")
	a.modelID, a.effort = "gpt-6-astra", "high"
	a.sessions["sid"] = &sessionState{modelID: "gpt-6-sol"}
	if err := a.SetModel(t.Context(), "sid", "gpt-6-sol"); err != nil {
		t.Fatal(err)
	}
	if got, _ := a.Effort("sid"); got != "high" {
		t.Fatalf("same session model lost inherited effort: %s", got)
	}
	if got, _ := a.Effort(""); got != "auto" {
		t.Fatalf("changed default model kept previous model's effort: %s", got)
	}
}

func TestComplexWaitsForModelDiscovery(t *testing.T) {
	a := &Agent{modelID: "local-deployment"}
	if got := roleModelID(t, a, nil, "complex"); got != "local-deployment" {
		t.Fatalf("undiscovered complex role guessed unavailable model %q", got)
	}
	a.complexModel = "explicit-complex"
	if got := roleModelID(t, a, nil, "complex"); got != "explicit-complex" {
		t.Fatalf("explicit complex model lost before discovery: %q", got)
	}
	a.complexModel = ""
	a.upstreamModels = map[string]bool{"local-deployment": true, "gpt-6-astra": true}
	if got := roleModelID(t, a, nil, "complex"); got != "gpt-6-astra" {
		t.Fatalf("discovered complex model = %q", got)
	}
}

func TestModelOptionsAdvertiseSupportedEfforts(t *testing.T) {
	a := upstreamAgent("openai/gpt-6-astra", "claude-sonnet-5-5", "qwen3.8:27b-mlx", "local-deployment")
	a.modelID = "local-deployment"
	options, _ := a.Models("")
	for _, option := range options {
		if err := a.SetModel(t.Context(), "", option.ID); err != nil {
			t.Fatal(err)
		}
		_, supported := a.Effort("")
		if !slices.Equal(supported, append([]string{"auto"}, option.Efforts...)) {
			t.Fatalf("%s advertised %v, picker supports %v", option.ID, option.Efforts, supported)
		}
		for _, effort := range option.Efforts {
			if err := a.SetEffort(t.Context(), "", effort); err != nil {
				t.Fatalf("%s rejected advertised effort %s: %v", option.ID, effort, err)
			}
		}
	}
}

func TestModelClass(t *testing.T) {
	tests := map[string]model.Class{
		"gpt-6-astra":       model.ClassLarge,
		"claude-opus-5-5":   model.ClassLarge,
		"claude-opus-5":     model.ClassLarge,
		"claude-opus-4-8":   model.ClassLarge,
		"gpt-5.6-sol":       model.ClassLarge,
		"claude-fable-5":    model.ClassLarge,
		"claude-sonnet-5-5": model.ClassMedium,
		"claude-sonnet-5":   model.ClassMedium,
		"gpt-5.6-terra":     model.ClassMedium,
		"gpt-5.3-codex":     model.ClassMedium,
		"claude-haiku-4-5":  model.ClassSmall,
		"gpt-5.6-luna":      model.ClassSmall,
		"deepseek-v4-flash": model.ClassSmall,
	}
	for id, want := range tests {
		if got := model.ClassOf(id); got != want {
			t.Errorf("ModelClassOf(%q) = %d, want %d", id, got, want)
		}
	}

	if model.Family("claude-sonnet-5") != "claude" || model.Family("gpt-5.6-sol") != "gpt" {
		t.Fatal("ModelFamilyOf broken")
	}
}

func TestExplicitDelegationModelsDoNotChangeSessionSelection(t *testing.T) {
	a := upstreamAgent("claude-sonnet-5", "claude-opus-4-8", "claude-haiku-4-5", "claude-fable-5")
	a.complexModel = "claude-fable-5"
	a.utilityModel = "claude-sonnet-5"
	s := &sessionState{modelID: "claude-opus-4-8"}
	for _, mode := range []sessionMode{modeAgent, modePlan} {
		s.setMode(mode)
		for role, want := range map[string]string{
			"default": "claude-opus-4-8", "complex": "claude-fable-5", "plan": "claude-fable-5", "utility": "claude-sonnet-5",
		} {
			if got := roleModelID(t, a, s, role); got != want {
				t.Fatalf("%s/%s model = %q, want %q", mode, role, got, want)
			}
		}
	}
}

func TestUnavailableDelegationTierKeepsSelectedModel(t *testing.T) {
	a := upstreamAgent("claude-sonnet-5", "gpt-6-sol")
	a.modelID = "gpt-6-sol"
	for _, role := range []string{"complex", "utility"} {
		if got := roleModelID(t, a, nil, role); got != "gpt-6-sol" {
			t.Fatalf("unavailable %s tier replaced selected model with %q", role, got)
		}
	}
	a.complexModel = "missing-model"
	if got := roleModelID(t, a, nil, "complex"); got != "gpt-6-sol" {
		t.Fatalf("unavailable override replaced selected model with %q", got)
	}
}

func TestWebSessionSettingsDoNotChangeOtherSessionsOrDefaults(t *testing.T) {
	a := upstreamAgent("gpt-5.4", "gpt-5.5")
	a.cfg.IsolateSessions = true
	a.modelID = "gpt-5.4"
	a.sessions["one"] = &sessionState{}
	a.sessions["two"] = &sessionState{}
	if err := a.SetModel(context.Background(), "one", "gpt-5.5"); err != nil {
		t.Fatal(err)
	}
	if err := a.SetEffort(context.Background(), "one", "high"); err != nil {
		t.Fatal(err)
	}
	if _, got := a.Models("one"); got != "gpt-5.5" {
		t.Fatalf("first model: %s", got)
	}
	for _, sid := range []string{"two", ""} {
		if _, got := a.Models(sid); got != "gpt-5.4" {
			t.Fatalf("%q model changed: %s", sid, got)
		}
		if got, _ := a.Effort(sid); got == "high" {
			t.Fatalf("%q effort changed", sid)
		}
	}
}
