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
		{"wingman", "Wingman", ClassMedium, 400_000, 128_000},
		{"wingman-mini", "Wingman Mini", ClassSmall, 400_000, 128_000},
		{"wingman-cyber", "Wingman Cyber", ClassMedium, 400_000, 128_000},
		{"thinkingmachines/Inkling-2-Small", "Inkling 2 Small", ClassSmall, 1_048_576, 131_072},
		{"thinkingmachines/Inkling-2-Mini", "Inkling 2 Mini", ClassSmall, 1_048_576, 131_072},
		{"microsoft/MAI-Cyber-2-Flash", "MAI Cyber 2 Flash", ClassMedium, 1_000_000, 64_000},
		{"MAI-Cyber-1.1-Flash", "MAI Cyber 1.1 Flash", ClassMedium, 256_000, 64_000},
		{"MAI-Cyber-1-Flash", "MAI Cyber 1 Flash", ClassMedium, 256_000, 64_000},
		{"kimi-k3", "Kimi K3", ClassLarge, 1_048_576, 131_072},
		{"glm-5.3", "GLM 5.3", ClassMedium, 1_000_000, 131_072},
		{"gemini-3.7-flash", "Gemini 3.7 Flash", ClassMedium, 1_114_112, 65_536},
		{"gemini-4-argon", "Gemini 4 Argon", ClassLarge, 1_048_576, 65_536},
		{"gemini-4-carbon", "Gemini 4 Carbon", ClassLarge, 1_048_576, 65_536},
		{"gemini-4-neon", "Gemini 4 Neon", ClassMedium, 1_048_576, 65_536},
		{"gemini-4-hydrogen", "Gemini 4 Hydrogen", ClassMedium, 1_048_576, 65_536},
		{"minimax-m3", "MiniMax M3", ClassLarge, 1_000_000, 128_000},
		{"MiniMax-M3", "MiniMax M3", ClassLarge, 1_000_000, 128_000},
		{"grok-4.6", "Grok 4.6", ClassLarge, 500_000, 500_000},
		{"grok-4.7", "Grok 4.7", ClassLarge, 500_000, 500_000},
		{"gemini-3.8-flash", "Gemini 3.8 Flash", ClassMedium, 1_114_112, 65_536},
		{"glm-5.3-flash", "GLM 5.3 Flash", ClassSmall, 1_000_000, 131_072},
		{"deepseek-v4.1-flash", "DeepSeek V4.1 Flash", ClassSmall, 1_000_000, 384_000},
		{"mistral-large-4", "Mistral Large 4", ClassLarge, 1_048_576, 262_144},
		{"qwen/qwen4-max", "Qwen 4 Max", ClassLarge, 1_000_000, 131_072},
		{"Qwen/Qwen4-35B-A3B", "Qwen4 35B", ClassSmall, 1_000_000, 131_072},
		{"qwen3.8-flash", "Qwen 3.8 Flash", ClassSmall, 1_000_000, 131_072},
		{"claude-sonnet-5-5", "Claude Sonnet 5.5", ClassMedium, 1_000_000, 128_000},
		{"claude-haiku-5-5", "Claude Haiku 5.5", ClassSmall, 1_000_000, 128_000},
		{"claude-opus-5-5", "Claude Opus 5.5", ClassLarge, 1_000_000, 128_000},
		{"claude-fable-5-2", "Claude Fable 5.2", ClassLarge, 1_000_000, 128_000},
		{"claude-fable-5-1", "Claude Fable 5.1", ClassLarge, 1_000_000, 128_000},
		{"claude-mythos-5-1", "Claude Mythos 5.1", ClassLarge, 1_000_000, 128_000},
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
		"MiniMax-M3":         true,
		"grok-4.6":           true,
		"qwen/qwen4-max":     true,
		"qwen4-35b-a3b":      true,
		"qwen3.8-max":        true,
		"inkling-2-mini":     true,
		"inkling-2-small":    true,

		"MAI-Cyber-2-Flash":   true,
		"MAI-Cyber-1.1-Flash": true,
		"MAI-Cyber-1-Flash":   true,
	})

	ids := make([]string, 0, len(available))
	for _, m := range available {
		ids = append(ids, m.ID)
	}

	want := []string{
		"gpt-6.3-astra", "gpt-6.2-astra", "openai/gpt-6.2-sol", "gpt-6.1-sol", "gpt-6.1-terra",
		"gpt-6-astra", "gpt-6-sol", "gpt-6-luna", "gpt-5-mini",
		"claude-sonnet-5-5", "glm-5.3", "kimi-k3", "MiniMax-M3", "grok-4.6",
		"qwen/qwen4-max", "qwen4-35b-a3b", "qwen3.8-max",
		"inkling-2-small", "inkling-2-mini",
		"MAI-Cyber-2-Flash", "MAI-Cyber-1.1-Flash", "MAI-Cyber-1-Flash",
	}
	if !slices.Equal(ids, want) {
		t.Fatalf("Available() ids = %v, want %v", ids, want)
	}
}

func TestWingmanDeployments(t *testing.T) {
	const cyber = "~wingman/WINGMAN-CYBER:latest"
	available := Available(map[string]bool{
		"wingman":              true,
		"wingman-cyber":        true,
		cyber:                  true,
		"wingman-mini":         true,
		"wingman-experimental": true,
		"openai/wingman-cyber": true,
		"gpt-6.2-sol":          true,
	})
	var ids []string
	for _, m := range available {
		ids = append(ids, m.ID)
		if m.Namespace == "wingman" && (m.ContextTokens() != 400_000 || m.OutputTokens() != 128_000 || m.InputTokens() != 272_000) {
			t.Errorf("unexpected limits for %q: %+v", m.ID, m)
		}
	}
	if want := []string{"gpt-6.2-sol", "wingman", cyber, "wingman-mini"}; !slices.Equal(ids, want) {
		t.Fatalf("Available() IDs = %v, want %v", ids, want)
	}
	if got := CanonicalID(cyber); got != "wingman-cyber" {
		t.Errorf("CanonicalID(%q) = %q, want wingman-cyber", cyber, got)
	}
}

func TestClaude51ModelAvailability(t *testing.T) {
	available := Available(map[string]bool{
		"claude-fable-5-1":  true,
		"claude-mythos-5-1": true,
	})

	ids := make([]string, 0, len(available))
	for _, m := range available {
		ids = append(ids, m.ID)
	}

	if want := []string{"claude-fable-5-1", "claude-mythos-5-1"}; !slices.Equal(ids, want) {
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
	want := []string{"~anthropic/CLAUDE-FABLE-5-2:latest", "claude-fable-5-1", "claude-fable-5"}
	if !slices.Equal(ids, want) {
		t.Fatalf("Available() ids = %v, want %v", ids, want)
	}
}

func TestAlwaysThinkingClaudeEfforts(t *testing.T) {
	want := []string{"low", "medium", "high", "xhigh", "max"}
	for _, id := range []string{"claude-sonnet-5-5", "claude-opus-5-5", "claude-fable-5", "claude-fable-5-1", "claude-fable-5-2", "claude-mythos-5", "claude-mythos-5-1"} {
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
	for _, id := range []string{"gemini-4-carbon", "gemini-4-argon", "~google/GEMINI-4-CARBON:latest"} {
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
		"gemini-4-argon":           true,
		"google/gemini-4-hydrogen": true,
		"gemini-4-neon":            true,
		"google/gemini-4-carbon":   true,
		"gemini-3.8-flash":         true,
	})
	ids := make([]string, 0, len(available))
	for _, m := range available {
		ids = append(ids, m.ID)
	}
	want := []string{"google/gemini-4-carbon", "gemini-4-argon", "gemini-4-neon", "google/gemini-4-hydrogen", "gemini-3.8-flash"}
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
		{"nemotron-3-ultra:cloud", "Nemotron 3 Ultra", ClassLarge, []string{"none", "medium", "high"}},
		{"nvidia/nemotron-3-ultra-550b-a55b", "Nemotron 3 Ultra", ClassLarge, []string{"none", "medium", "high"}},
		{"nvidia/nemotron-3.5-super-vl", "Nemotron 3.5 Super", ClassMedium, []string{"none", "medium", "high"}},
		{"nemotron-3.5-super:120b-a12b-q4_K_M", "Nemotron 3.5 Super", ClassMedium, []string{"none", "medium", "high"}},
		{"nemotron-3.5-bolt:74b-a9b-iq2", "Nemotron 3.5 Bolt", ClassMedium, []string{"none", "medium", "high"}},
		{"nvidia/NVIDIA-Nemotron-3.5-Bolt-74B-A9B-24GB", "Nemotron 3.5 Bolt", ClassMedium, []string{"none", "medium", "high"}},
		{"nvidia/nemotron-3.5-lightning:free", "Nemotron 3.5 Lightning", ClassSmall, []string{"none", "high"}},
		{"nvidia/nemotron-3-super-120b-a12b", "Nemotron 3 Super", ClassMedium, []string{"none", "low", "high"}},
		{"nvidia/NVIDIA-Nemotron-3-Super-120B-A12B-FP8", "Nemotron 3 Super", ClassMedium, []string{"none", "low", "high"}},
		{"nemotron-3-nano:4b", "Nemotron 3 Nano", ClassSmall, []string{"none", "high"}},
		{"nvidia/nemotron-3-nano-30b-a3b", "Nemotron 3 Nano", ClassSmall, []string{"none", "high"}},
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

	if got, ok := Find("qwen/nemotron-3-super"); ok {
		t.Fatalf("Find(qwen/nemotron-3-super) = %+v; want no cross-provider match", got)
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

func TestDeepSeekFlash0731IsPreferred(t *testing.T) {
	available := Available(map[string]bool{
		"deepseek/deepseek-v4-flash":      true,
		"deepseek/deepseek-v4-flash-0731": true,
	})

	if len(available) != 2 {
		t.Fatalf("Available() = %+v, want both DeepSeek Flash models", available)
	}
	if available[0].ID != "deepseek/deepseek-v4-flash-0731" || available[1].ID != "deepseek/deepseek-v4-flash" {
		t.Fatalf("Available() ids = [%q, %q], want 0731 before normal Flash", available[0].ID, available[1].ID)
	}
}

func TestOllamaModelMapping(t *testing.T) {
	t.Setenv("WINGMAN_CONTEXT_WINDOW_MODE", "full")

	cases := []struct {
		id      string
		name    string
		context int
	}{
		{"qwen3.7:27b-mlx", "Qwen 3.7 Plus", 1_000_000},
		{"qwen3.8:27b-mlx", "Qwen 3.8", 262_144},
		{"qwen3.8-27b:latest", "Qwen 3.8", 262_144},
		{"qwen3.8-max:latest", "Qwen 3.8 Max", 1_000_000},
		{"qwen/qwen3.8-27b", "Qwen 3.8", 262_144},
		{"qwen/qwen3.8-max", "Qwen 3.8 Max", 1_000_000},
		{"qwen/qwen3.8-2.4t-a95b", "Qwen 3.8 Max", 1_000_000},
		{"qwen/qwen3.8-max-0902", "Qwen 3.8 Max", 1_000_000},
		{"qwen/qwen3.8-flash", "Qwen 3.8 Flash", 1_000_000},
		{"deepseek/deepseek-flash", "DeepSeek V4.1 Flash", 1_000_000},
		{"deepseek/deepseek-v4.1-flash-1017", "DeepSeek V4.1 Flash", 1_000_000},
		{"deepseek/deepseek-v4-pro-0813", "DeepSeek V4 Pro", 1_000_000},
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

	available := Available(map[string]bool{"qwen3.7:27b-mlx": true})
	if len(available) != 1 || available[0].ID != "qwen3.7:27b-mlx" || available[0].Name != "Qwen 3.7 Plus" {
		t.Fatalf("Available() = %+v, want the Ollama model mapped to Qwen 3.7 Plus", available)
	}

	available = Available(map[string]bool{"qwen/qwen3.8-27b": true})
	if len(available) != 1 || available[0].ID != "qwen/qwen3.8-27b" || available[0].Name != "Qwen 3.8" {
		t.Fatalf("Available() = %+v, want the OpenRouter model mapped to Qwen 3.8", available)
	}
}

func TestCanonicalID(t *testing.T) {
	for id, want := range map[string]string{
		"openai/gpt-5.6":                     "gpt-5.6-sol",
		"~openai/GPT-6-ASTRA:latest":         "gpt-6-astra",
		"~openai/GPT-6.1-SOL:latest":         "gpt-6.1-sol",
		"~openai/GPT-6.1-TERRA:latest":       "gpt-6.1-terra",
		"qwen/qwen4-35b":                     "qwen4-35b-a3b",
		"qwen/qwen3.8-27b:Q4_K_M":            "qwen3.8",
		"anthropic/claude-sonnet-5-5:latest": "claude-sonnet-5-5",
		"MiniMax-M3":                         "minimax-m3",
		"MAI-Cyber-Flash":                    "MAI-Cyber-Flash",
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
		"anthropic/claude-sonnet-5":   "Claude Sonnet 5",
		"anthropic/claude-sonnet-5-5": "Claude Sonnet 5.5",
		"anthropic/claude-haiku-5-5":  "Claude Haiku 5.5",
		"anthropic/claude-opus-5-5":   "Claude Opus 5.5",
		"anthropic/claude-fable-5-1":  "Claude Fable 5.1",
		"anthropic/claude-mythos-5-1": "Claude Mythos 5.1",
		"openai/gpt-5.6-sol":          "GPT 5.6 Sol",
		"openai/gpt-6-astra":          "GPT 6 Astra",
		"openai/gpt-6.1-sol":          "GPT 6.1 Sol",
		"openai/gpt-6.1-terra":        "GPT 6.1 Terra",
		"openai/gpt-6-sol":            "GPT 6 Sol",
		"openai/gpt-6-luna":           "GPT 6 Luna",
		"google/gemini-3.1-pro":       "Gemini 3.1 Pro",
		"google/gemini-4-carbon":      "Gemini 4 Carbon",
		"google/gemini-4-neon":        "Gemini 4 Neon",
		"z-ai/glm-5.3":                "GLM 5.3",
		"deepseek/deepseek-v4-pro":    "DeepSeek V4 Pro",
		"mistralai/mistral-medium":    "Mistral Medium 3.5",
		"moonshotai/kimi-k3":          "Kimi K3",
		"minimax/minimax-m3":          "MiniMax M3",
		"x-ai/grok-4.6":               "Grok 4.6",
		"qwen/qwen3.8-27b":            "Qwen 3.8",
	}

	for id, name := range cases {
		got, ok := Find(id)
		if !ok || got.ID != id || got.Name != name {
			t.Errorf("Find(%q) = %+v, %v; want name %q", id, got, ok, name)
		}
	}

	for _, id := range []string{"anthropic/gpt-5.6-sol", "openai/claude-sonnet-5", "unknown/qwen3.8-27b"} {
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
		{"MiniMax-M3", "minimax", ClassLarge},
		{"grok-4.6", "grok", ClassLarge},
		{"gpt-6-astra", "gpt", ClassLarge},
		{"gpt-6-sol", "gpt", ClassMedium},
		{"gpt-6-luna", "gpt", ClassSmall},
		{"claude-opus-5-5", "claude", ClassLarge},
		{"claude-sonnet-5-5", "claude", ClassMedium},
		{"anthropic/claude-sonnet-5-5", "claude", ClassMedium},
		{"~openai/GPT-6-ASTRA:latest", "gpt", ClassLarge},
		{"google/gemini-3.7-flash", "gemini", ClassMedium},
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
		"claude-haiku-4-6",
		"gpt-5.4-nano",
		"glm-5",
		"glm-5.1",
		"glm-4.7",
		"glm-4.7-flash",
		"kimi-k2.6",
		"kimi-k2.7-code",
		"kimi-k2.7-code-highspeed",
		"qwen3.6",
		"qwen3.6-plus",
		"qwen3.6-flash",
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
