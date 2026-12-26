package model

import (
	"slices"
	"testing"
)

func TestCurrentProviderModels(t *testing.T) {
	t.Setenv("WINGMAN_CONTEXT_WINDOW_MODE", "full")

	cases := []struct {
		id      string
		name    string
		class   Class
		context int
		output  int
	}{
		{"thinkingmachines/Inkling-2-Small", "Inkling 2 Small", ClassSmall, 1_048_576, 131_072},
		{"thinkingmachines/Inkling-2-Mini", "Inkling 2 Mini", ClassSmall, 1_048_576, 131_072},
		{"kimi-k3.1-pro", "Kimi K3.1 Pro", ClassLarge, 1_048_576, 131_072},
		{"moonshotai/kimi-k3.1-pro", "Kimi K3.1 Pro", ClassLarge, 1_048_576, 131_072},
		{"kimi-k3", "Kimi K3", ClassLarge, 1_048_576, 131_072},
		{"glm-5.4", "GLM 5.4", ClassMedium, 1_000_000, 131_072},
		{"z-ai/glm-5.4", "GLM 5.4", ClassMedium, 1_000_000, 131_072},
		{"glm-5.3", "GLM 5.3", ClassMedium, 1_000_000, 131_072},
		{"gemini-4-carbon", "Gemini 4 Carbon", ClassLarge, 1_048_576, 65_536},
		{"gemini-4-neon", "Gemini 4 Neon", ClassMedium, 1_048_576, 65_536},
		{"google/gemini-helium", "Gemini Helium", ClassMedium, 1_048_576, 65_536},
		{"gemini-4-hydrogen", "Gemini 4 Hydrogen", ClassMedium, 1_048_576, 65_536},
		{"grok-4.6", "Grok 4.6", ClassLarge, 500_000, 500_000},
		{"grok-4.7", "Grok 4.7", ClassLarge, 500_000, 500_000},
		{"glm-5.3-flash", "GLM 5.3 Flash", ClassSmall, 1_000_000, 131_072},
		{"deepseek-v4.1-flash", "DeepSeek V4.1 Flash", ClassSmall, 1_000_000, 384_000},
		{"mistralai/mistral-5-flash", "Mistral 5 Flash", ClassMedium, 1_048_576, 262_144},
		{"mistralai/mistral-5-nano", "Mistral 5 Nano", ClassSmall, 1_048_576, 262_144},
		{"mistral-large-4", "Mistral Large 4", ClassLarge, 1_048_576, 262_144},
		{"mistral-small-4", "Mistral Small 4", ClassSmall, 256_000, 256_000},
		{"mistralai/mistral-small-2603", "Mistral Small 4", ClassSmall, 256_000, 256_000},
		{"qwen/qwen4-max", "Qwen 4 Max", ClassLarge, 1_000_000, 131_072},
		{"Qwen/Qwen4-35B-A3B", "Qwen4 35B", ClassSmall, 1_000_000, 131_072},
		{"qwen/qwen3.8-27b", "Qwen 3.8", ClassMedium, 262_144, 65_536},
		{"claude-sonnet-5-6", "Claude Sonnet 5.6", ClassMedium, 1_000_000, 128_000},
		{"claude-sonnet-5-5", "Claude Sonnet 5.5", ClassMedium, 1_000_000, 128_000},
		{"claude-haiku-5-5", "Claude Haiku 5.5", ClassSmall, 1_000_000, 128_000},
		{"claude-opus-5-5", "Claude Opus 5.5", ClassLarge, 1_000_000, 128_000},
		{"claude-fable-5-2", "Claude Fable 5.2", ClassLarge, 1_000_000, 128_000},
		{"gpt-6.3-astra", "GPT 6.3 Astra", ClassLarge, 1_050_000, 128_000},
		{"gpt-6.2-astra", "GPT 6.2 Astra", ClassLarge, 1_050_000, 128_000},
		{"gpt-6.2-sol", "GPT 6.2 Sol", ClassMedium, 1_050_000, 128_000},
		{"gpt-6-astra", "GPT 6 Astra", ClassLarge, 1_050_000, 128_000},
		{"gpt-6.1-sol", "GPT 6.1 Sol", ClassMedium, 1_050_000, 128_000},
		{"gpt-6.1-terra", "GPT 6.1 Terra", ClassMedium, 1_050_000, 128_000},
		{"gpt-6-sol", "GPT 6 Sol", ClassMedium, 1_050_000, 128_000},
		{"gpt-6-luna", "GPT 6 Luna", ClassSmall, 1_050_000, 128_000},
	}

	for _, tc := range cases {
		t.Run(tc.id, func(t *testing.T) {
			got, ok := Find(tc.id)
			if !ok {
				t.Fatalf("Find(%q) failed", tc.id)
			}
			if got.ID != tc.id || got.Name != tc.name || got.Class != tc.class || got.ContextTokens() != tc.context || got.OutputTokens() != tc.output {
				t.Fatalf("Find(%q) = %+v, want id=%q name=%q class=%v context=%d output=%d", tc.id, got, tc.id, tc.name, tc.class, tc.context, tc.output)
			}
		})
	}
}

func TestCurrentProviderModelAvailability(t *testing.T) {
	available := Available(map[string]bool{
		"gpt-6.3-astra":      true,
		"openai/gpt-6.2-sol": true,
		"claude-sonnet-5-5":  true,
		"gpt-6.2-astra":      true,
		"gpt-6-astra":        true,
		"gpt-6.1-sol":        true,
		"gpt-6.1-terra":      true,
		"gpt-6-sol":          true,
		"gpt-6-luna":         true,
		"gpt-5-mini":         true,
		"gpt-5.4-nano":       true,
		"kimi-k3":            true,
		"glm-5.3":            true,
		"grok-4.6":           true,
		"qwen/qwen4-max":     true,
		"qwen4-35b-a3b":      true,
		"qwen3.8":            true,
		"inkling-2-mini":     true,
		"inkling-2-small":    true,
	})

	ids := make([]string, 0, len(available))
	for _, m := range available {
		ids = append(ids, m.ID)
	}

	want := []string{
		"gpt-6.3-astra", "gpt-6.2-astra", "openai/gpt-6.2-sol", "gpt-6.1-sol", "gpt-6.1-terra",
		"gpt-6-astra", "gpt-6-sol", "gpt-6-luna",
		"claude-sonnet-5-5", "glm-5.3", "kimi-k3", "grok-4.6",
		"qwen/qwen4-max", "qwen4-35b-a3b", "qwen3.8",
		"inkling-2-small", "inkling-2-mini",
	}
	if !slices.Equal(ids, want) {
		t.Fatalf("Available() ids = %v, want %v", ids, want)
	}
}

func TestFable52ModelAvailability(t *testing.T) {
	available := Available(map[string]bool{
		"claude-fable-5":                     true,
		"claude-fable-5-1":                   true,
		"~anthropic/CLAUDE-FABLE-5-2:latest": true,
	})
	ids := make([]string, 0, len(available))
	for _, m := range available {
		ids = append(ids, m.ID)
	}
	want := []string{"~anthropic/CLAUDE-FABLE-5-2:latest"}
	if !slices.Equal(ids, want) {
		t.Fatalf("Available() ids = %v, want %v", ids, want)
	}
}

func TestOpenRouterModelAvailability(t *testing.T) {
	available := Available(map[string]bool{
		"~openai/gpt-astra-latest":              true,
		"openai/gpt-6.3-astra":                  true,
		"openai/gpt-6.3-astra:batch":            true,
		"anthropic/claude-opus-5.5":             true,
		"anthropic/claude-sonnet-5.5":           true,
		"anthropic/claude-haiku-5.5":            true,
		"anthropic/claude-fable-5.2":            true,
		"google/gemini-4-hydrogen":              true,
		"google/gemini-helium":                  true,
		"~google/gemini-helium-latest":          true,
		"deepseek/deepseek-v4.1-flash":          true,
		"deepseek/deepseek-v4.1-flash-1017":     true,
		"deepseek/deepseek-v4.1-flash-1214":     true,
		"deepseek/deepseek-v4.1-flash-1214:tee": true,
		"qwen/qwen4-max":                        true,
		"qwen/qwen4-35b-a3b":                    true,
		"qwen/qwen3.8-27b":                      true,
		"qwen/qwen3.8-max-0902":                 true,
		"qwen/qwen3.8-flash":                    true,
		"qwen/qwen3.7-max":                      true,
		"qwen/qwen3.7-plus":                     true,
		"qwen/qwen3.5-plus-20260420":            true,
		"nvidia/nemotron-3.5-lightning:free":    true,
	})
	var ids []string
	for _, m := range available {
		ids = append(ids, m.ID)
	}
	want := []string{
		"openai/gpt-6.3-astra",
		"anthropic/claude-opus-5.5", "anthropic/claude-sonnet-5.5", "anthropic/claude-haiku-5.5", "anthropic/claude-fable-5.2",
		"google/gemini-helium", "google/gemini-4-hydrogen",
		"deepseek/deepseek-v4.1-flash-1214",
		"qwen/qwen4-max", "qwen/qwen4-35b-a3b", "qwen/qwen3.8-27b",
		"nvidia/nemotron-3.5-lightning:free",
	}
	if !slices.Equal(ids, want) {
		t.Fatalf("Available() ids = %v, want %v", ids, want)
	}
}

func TestAlwaysThinkingClaudeEfforts(t *testing.T) {
	want := []string{"low", "medium", "high", "xhigh", "max"}
	for _, id := range []string{"claude-sonnet-5-6", "claude-sonnet-5-5", "claude-opus-5-5", "claude-fable-5-2"} {
		t.Run(id, func(t *testing.T) {
			got, ok := Find(id)
			if !ok {
				t.Fatalf("Find(%q) failed", id)
			}
			if !slices.Equal(got.Efforts, want) {
				t.Fatalf("Find(%q).Efforts = %v, want %v", id, got.Efforts, want)
			}
		})
	}
}

func TestGPT6Verbosity(t *testing.T) {
	for _, id := range []string{"gpt-6-astra", "gpt-6-sol", "gpt-6-luna"} {
		t.Run(id, func(t *testing.T) {
			got, ok := Find(id)
			if !ok {
				t.Fatalf("Find(%q) failed", id)
			}
			if got.Verbosity != "low" {
				t.Fatalf("Find(%q).Verbosity = %q, want low", id, got.Verbosity)
			}
		})
	}
}

// Gemini 4 models share one window between input, thinking, and output, and
// offer three thinking levels.
func TestGemini4LimitsAndEfforts(t *testing.T) {
	for _, id := range []string{"gemini-4-carbon", "~google/GEMINI-4-CARBON:latest"} {
		t.Run(id, func(t *testing.T) {
			got, ok := Find(id)
			if !ok {
				t.Fatalf("Find(%q) failed", id)
			}
			if got.InputTokens() != 1_048_576-65_536 {
				t.Fatalf("InputTokens() = %d, want the shared window minus output", got.InputTokens())
			}
			if want := []string{"low", "medium", "high"}; !slices.Equal(got.Efforts, want) {
				t.Fatalf("Efforts = %v, want %v", got.Efforts, want)
			}
		})
	}
}

func TestGemini4NeonHydrogenSharedWindow(t *testing.T) {
	t.Setenv("WINGMAN_CONTEXT_WINDOW_MODE", "full")
	for _, id := range []string{"gemini-4-neon", "~google/GEMINI-4-NEON:latest", "gemini-4-hydrogen", "~google/GEMINI-4-HYDROGEN:latest"} {
		m, ok := Find(id)
		if !ok || m.InputTokens() != 983_040 || m.ContextTokens() != 1_048_576 || m.OutputTokens() != 65_536 {
			t.Fatalf("unexpected limits for %s: %+v", id, m)
		}
		if want := []string{"low", "medium", "high", "xhigh"}; !slices.Equal(m.Efforts, want) {
			t.Fatalf("Efforts for %s = %v, want %v", id, m.Efforts, want)
		}
	}
}

// Carbon is the stronger reasoning model, so it is the preferred Gemini 4 pick.
func TestGemini4ModelAvailability(t *testing.T) {
	available := Available(map[string]bool{
		"google/gemini-4-hydrogen": true,
		"gemini-4-neon":            true,
		"google/gemini-4-carbon":   true,
		"gemini-3.8-flash":         true,
	})
	ids := make([]string, 0, len(available))
	for _, m := range available {
		ids = append(ids, m.ID)
	}
	want := []string{"google/gemini-4-carbon", "gemini-4-neon", "google/gemini-4-hydrogen"}
	if !slices.Equal(ids, want) {
		t.Fatalf("Available() ids = %v, want %v", ids, want)
	}
}

func TestNemotronModels(t *testing.T) {
	cases := []struct {
		id      string
		name    string
		class   Class
		efforts []string
	}{
		{"nvidia/nemotron-3.5-super-vl", "Nemotron 3.5 Super", ClassMedium, []string{"none", "medium", "high"}},
		{"nemotron-3.5-super:120b-a12b-q4_K_M", "Nemotron 3.5 Super", ClassMedium, []string{"none", "medium", "high"}},
		{"nemotron-3.5-bolt:74b-a9b-iq2", "Nemotron 3.5 Bolt", ClassMedium, []string{"none", "medium", "high"}},
		{"nvidia/NVIDIA-Nemotron-3.5-Bolt-74B-A9B-24GB", "Nemotron 3.5 Bolt", ClassMedium, []string{"none", "medium", "high"}},
		{"nvidia/nemotron-3.5-lightning:free", "Nemotron 3.5 Lightning", ClassSmall, []string{"none", "high"}},
	}

	for _, tc := range cases {
		t.Run(tc.id, func(t *testing.T) {
			got, ok := Find(tc.id)
			if !ok {
				t.Fatalf("Find(%q) failed", tc.id)
			}
			if got.ID != tc.id || got.Name != tc.name || got.Class != tc.class || got.ContextTokens() != 262_144 || !slices.Equal(got.Efforts, tc.efforts) {
				t.Fatalf("Find(%q) = %+v, want name=%q class=%v context=262144 efforts=%v", tc.id, got, tc.name, tc.class, tc.efforts)
			}
			if family := Family(tc.id); family != "nemotron" {
				t.Fatalf("Family(%q) = %q, want nemotron", tc.id, family)
			}
		})
	}

	if got, ok := Find("qwen/nemotron-3.5-super"); ok {
		t.Fatalf("Find(qwen/nemotron-3.5-super) = %+v; want no cross-provider match", got)
	}
}

func TestQwen38Efforts(t *testing.T) {
	want := []string{"none", "low", "medium", "xhigh"}
	for _, id := range []string{"qwen3.8", "qwen3.8:27b-mlx", "qwen/qwen3.8-27b"} {
		t.Run(id, func(t *testing.T) {
			got, ok := Find(id)
			if !ok {
				t.Fatalf("Find(%q) failed", id)
			}
			if !slices.Equal(got.Efforts, want) {
				t.Fatalf("Find(%q).Efforts = %v, want %v", id, got.Efforts, want)
			}
		})
	}
}

func TestOllamaModelMapping(t *testing.T) {
	t.Setenv("WINGMAN_CONTEXT_WINDOW_MODE", "full")

	cases := []struct {
		id      string
		name    string
		context int
	}{
		{"qwen4-35b:latest", "Qwen4 35B", 1_000_000},
		{"qwen3.8:27b-mlx", "Qwen 3.8", 262_144},
		{"qwen3.8-27b:latest", "Qwen 3.8", 262_144},
		{"qwen/qwen3.8-27b", "Qwen 3.8", 262_144},
		{"deepseek/deepseek-flash", "DeepSeek V4.1 Flash", 1_000_000},
		{"deepseek/deepseek-v4.1-flash-1017", "DeepSeek V4.1 Flash", 1_000_000},
		{"openai/gpt-5.6-sol", "GPT 5.6 Sol", 1_050_000},
		{"openai/gpt-6-astra", "GPT 6 Astra", 1_050_000},
		{"GPT-5.6-SOL:27B-MLX", "GPT 5.6 Sol", 1_050_000},
	}

	for _, tc := range cases {
		got, ok := Find(tc.id)
		if !ok {
			t.Fatalf("Find(%q) failed", tc.id)
		}
		if got.ID != tc.id || got.Name != tc.name || got.ContextTokens() != tc.context {
			t.Fatalf("Find(%q) = %+v, want id=%q name=%q context=%d", tc.id, got, tc.id, tc.name, tc.context)
		}
	}

	available := Available(map[string]bool{"qwen3.7:27b-mlx": true, "qwen3.8:27b-mlx": true})
	if len(available) != 1 || available[0].ID != "qwen3.8:27b-mlx" || available[0].Name != "Qwen 3.8" {
		t.Fatalf("Available() = %+v, want the Ollama model mapped to Qwen 3.8", available)
	}

	available = Available(map[string]bool{"qwen/qwen3.8-27b": true})
	if len(available) != 1 || available[0].ID != "qwen/qwen3.8-27b" || available[0].Name != "Qwen 3.8" {
		t.Fatalf("Available() = %+v, want the OpenRouter model mapped to Qwen 3.8", available)
	}
}

func TestCanonicalID(t *testing.T) {
	for id, want := range map[string]string{
		"openai/gpt-6.3-astra":               "gpt-6.3-astra",
		"~google/gemini-helium-latest":       "gemini-helium",
		"~deepseek/deepseek-flash-latest":    "deepseek-v4.1-flash",
		"deepseek/deepseek-v4.1-flash-1214":  "deepseek-v4.1-flash",
		"anthropic/claude-sonnet-5.6":        "claude-sonnet-5-6",
		"anthropic/claude-sonnet-5.5":        "claude-sonnet-5-5",
		"openai/gpt-5.6":                     "gpt-5.6-sol",
		"~openai/GPT-6-ASTRA:latest":         "gpt-6-astra",
		"~openai/GPT-6.1-SOL:latest":         "gpt-6.1-sol",
		"~openai/GPT-6.1-TERRA:latest":       "gpt-6.1-terra",
		"qwen/qwen4-35b":                     "qwen4-35b-a3b",
		"qwen/qwen3.8-27b:Q4_K_M":            "qwen3.8",
		"anthropic/claude-sonnet-5-5:latest": "claude-sonnet-5-5",
		"anthropic/gpt-6-astra":              "anthropic/gpt-6-astra",
		"unknown/deployment:tag":             "unknown/deployment:tag",
		"gpt-5.6-sol-preview":                "gpt-5.6-sol-preview",
		"claude-sonnet-5-5-20260928":         "claude-sonnet-5-5-20260928",
	} {
		if got := CanonicalID(id); got != want {
			t.Errorf("CanonicalID(%q) = %q, want %q", id, got, want)
		}
		if resolved, ok := Find(id); ok && resolved.ID != id {
			t.Errorf("Find(%q) changed the backend's ID to %q", id, resolved.ID)
		}
	}
}

func TestProviderPrefixedModelMapping(t *testing.T) {
	for _, m := range Models {
		if m.Namespace == "" {
			t.Errorf("model %q has no provider namespace", m.ID)
		}
	}

	cases := map[string]string{
		"anthropic/claude-sonnet-5-5": "Claude Sonnet 5.5",
		"anthropic/claude-haiku-5-5":  "Claude Haiku 5.5",
		"anthropic/claude-opus-5-5":   "Claude Opus 5.5",
		"openai/gpt-5.6-sol":          "GPT 5.6 Sol",
		"openai/gpt-6-astra":          "GPT 6 Astra",
		"openai/gpt-6.1-sol":          "GPT 6.1 Sol",
		"openai/gpt-6.1-terra":        "GPT 6.1 Terra",
		"openai/gpt-6-sol":            "GPT 6 Sol",
		"openai/gpt-6-luna":           "GPT 6 Luna",
		"google/gemini-4-carbon":      "Gemini 4 Carbon",
		"google/gemini-4-neon":        "Gemini 4 Neon",
		"z-ai/glm-5.3":                "GLM 5.3",
		"moonshotai/kimi-k3":          "Kimi K3",
		"x-ai/grok-4.6":               "Grok 4.6",
		"qwen/qwen3.8-27b":            "Qwen 3.8",
	}

	for id, name := range cases {
		got, ok := Find(id)
		if !ok || got.ID != id || got.Name != name {
			t.Errorf("Find(%q) = %+v, %v; want name %q", id, got, ok, name)
		}
	}

	for _, id := range []string{"anthropic/gpt-5.6-sol", "openai/claude-sonnet-5-5", "unknown/qwen3.8-27b"} {
		if got, ok := Find(id); ok {
			t.Errorf("Find(%q) = %+v; want no cross-provider match", id, got)
		}
	}
}

func TestCurrentProviderModelClassification(t *testing.T) {
	cases := []struct {
		id     string
		family string
		class  Class
	}{
		{"kimi-k3", "kimi", ClassLarge},
		{"glm-5.3", "glm", ClassMedium},
		{"grok-4.6", "grok", ClassLarge},
		{"gpt-6-astra", "gpt", ClassLarge},
		{"gpt-6-sol", "gpt", ClassMedium},
		{"gpt-6-luna", "gpt", ClassSmall},
		{"claude-opus-5-5", "claude", ClassLarge},
		{"claude-sonnet-5-5", "claude", ClassMedium},
		{"anthropic/claude-sonnet-5-5", "claude", ClassMedium},
		{"~openai/GPT-6-ASTRA:latest", "gpt", ClassLarge},
		{"google/gemini-4-carbon", "gemini", ClassLarge},
		{"google/gemini-4-neon", "gemini", ClassMedium},
		{"qwen/qwen3.8-27b:latest", "qwen3", ClassMedium},
	}

	for _, tc := range cases {
		if got := Family(tc.id); got != tc.family {
			t.Errorf("Family(%q) = %q, want %q", tc.id, got, tc.family)
		}
		if got := ClassOf(tc.id); got != tc.class {
			t.Errorf("ClassOf(%q) = %v, want %v", tc.id, got, tc.class)
		}
	}
}

func TestRemovedModelsAreNotInCatalog(t *testing.T) {
	for _, id := range []string{
		"gemini-4-argon",
		"glm-5.2",
		"deepseek-v4-pro",
		"deepseek-v4-flash-0731",
		"deepseek-v4-flash",
		"mistral-medium",
		"mistral-small",
		"minimax-m3",
		"nemotron-3-ultra",
		"nemotron-3-super",
		"nemotron-3-nano",
		"wingman",
		"wingman-cyber",
		"wingman-mini",
		"gpt-5.5",
		"gpt-5.4",
		"gpt-5.4-mini",
		"gpt-5.3-codex",
		"gpt-5.3-codex-spark",
		"gpt-5.2-codex",
		"gpt-5.2",
		"gpt-5.1-codex-max",
		"gpt-5.1-codex",
		"gpt-5.1",
		"gpt-5.1-codex-mini",
		"gpt-5-codex",
		"gpt-5",
		"gpt-5-mini",
		"gemini-3.8-flash",
		"gemini-3.7-flash",
		"gemini-3.6-flash",
		"gemini-3.5-flash",
		"gemini-3.5-flash-lite",
		"gemini-3.1-pro",
		"gemini-3.1-flash-lite",
		"claude-fable-5-1",
		"claude-mythos-5-1",
		"claude-opus-5",
		"claude-fable-5",
		"claude-mythos-5",
		"claude-sonnet-5",
		"claude-opus-4-8",
		"claude-opus-4-7",
		"claude-opus-4-6",
		"claude-sonnet-4-6",
		"claude-opus-4-5",
		"claude-sonnet-4-5",
		"claude-haiku-4-5",
		"claude-haiku-4-6",
		"gpt-5.4-nano",
		"glm-5",
		"glm-5.1",
		"glm-4.7",
		"glm-4.7-flash",
		"kimi-k2.6",
		"kimi-k2.7-code",
		"kimi-k2.7-code-highspeed",
		"qwen3.8-max",
		"qwen3.8-2.4t-a95b",
		"qwen3.8-max-0902",
		"qwen3.8-flash",
		"qwen3.7-max",
		"qwen3.7-plus",
		"qwen3.7",
		"qwen3.6",
		"qwen3.6-plus",
		"qwen3.6-flash",
		"qwen3.5-plus",
		"qwen3.5",
		"qwen3.5-plus-02-15",
		"qwen3.5-plus-20260420",
		"qwen3",
		"qwen3-next",
		"qwen3-coder",
		"qwen3-coder-next",
		"qwen3-coder-plus",
		"qwen3-coder-flash",
		"qwen4-35b-a3b-fp8",
	} {
		if _, ok := Find(id); ok {
			t.Errorf("removed model %q is still in the catalog", id)
		}
	}
}

func TestKimiK3HasNoCustomEffortProtocol(t *testing.T) {
	m, ok := Find("kimi-k3")
	if !ok {
		t.Fatal("Kimi K3 missing from catalog")
	}
	if m.Effort != "" || len(m.Efforts) != 0 {
		t.Fatalf("Kimi K3 effort configuration = %q/%v, want none", m.Effort, m.Efforts)
	}
}

// With no effort selected: Codex 0.177.4 with its live model list of 2026-12-13, Claude Code 2.1.346 and Antigravity 1.5.30.
func TestDefaultEffortFollowsVendorAgent(t *testing.T) {
	for id, want := range map[string]string{
		"gpt-6.3-astra": "medium", "gpt-6.2-astra": "low", "gpt-6.2-sol": "low", "gpt-6.1-sol": "low",
		"gpt-6.1-terra": "low", "gpt-6-astra": "medium", "gpt-5.6-sol": "low",
		"gpt-6-sol": "medium", "gpt-6-luna": "medium", "gpt-5.6-terra": "medium", "gpt-5.6-luna": "medium",

		"claude-sonnet-5-6": "medium", "claude-opus-5-5": "medium", "claude-sonnet-5-5": "medium", "claude-haiku-5-5": "medium", "claude-fable-5-2": "medium",

		"gemini-4-carbon": "medium", "gemini-4-neon": "medium", "gemini-4-hydrogen": "medium",

		"glm-5.4": "", "kimi-k3.1-pro": "", "deepseek-v4.1-flash": "",
	} {
		m, ok := Find(id)
		if !ok {
			t.Errorf("%s missing from catalog", id)
			continue
		}
		if m.Effort != want {
			t.Errorf("%s default effort = %q, want %q", id, m.Effort, want)
		}
	}
}

func TestDefaultEffortIsSupported(t *testing.T) {
	for _, m := range Models {
		if m.Effort != "" && len(m.Efforts) > 0 && !slices.Contains(m.Efforts, m.Effort) {
			t.Errorf("%s default effort %q is not in %v", m.ID, m.Effort, m.Efforts)
		}
	}
}
