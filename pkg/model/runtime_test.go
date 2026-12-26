package model

import (
	"slices"
	"testing"
)

func TestModelRuntimeFields(t *testing.T) {
	t.Setenv("WINGMAN_CONTEXT_WINDOW_MODE", "")
	t.Setenv("WINGMAN_LARGE_CONTEXT", "")

	cases := []struct {
		id      string
		window  int
		efforts []string
	}{
		{"claude-sonnet-5-6", 1_000_000, []string{"low", "medium", "high", "xhigh", "max"}},
		{"claude-sonnet-5-5", 1_000_000, []string{"low", "medium", "high", "xhigh", "max"}},
		{"claude-haiku-5-5", 1_000_000, []string{"none", "low", "medium", "high", "xhigh", "max"}},
		{"claude-opus-5-5", 1_000_000, []string{"low", "medium", "high", "xhigh", "max"}},
		{"claude-fable-5-2", 1_000_000, []string{"low", "medium", "high", "xhigh", "max"}},
		{"~anthropic/CLAUDE-FABLE-5-2:latest", 1_000_000, []string{"low", "medium", "high", "xhigh", "max"}},
		{"gpt-6.3-astra", 272_000, []string{"low", "medium", "high", "xhigh", "max"}},
		{"openai/gpt-6.3-astra", 272_000, []string{"low", "medium", "high", "xhigh", "max"}},
		{"gpt-6.2-astra", 272_000, []string{"low", "medium", "high", "xhigh", "max"}},
		{"gpt-6.2-sol", 272_000, []string{"low", "medium", "high", "xhigh", "max"}},
		{"gpt-6-astra", 272_000, []string{"low", "medium", "high", "xhigh", "max"}},
		{"gpt-6.1-sol", 272_000, []string{"low", "medium", "high", "xhigh", "max"}},
		{"gpt-6.1-terra", 272_000, []string{"none", "low", "medium", "high", "xhigh", "max"}},
		{"gpt-6-sol", 272_000, []string{"none", "low", "medium", "high", "xhigh", "max"}},
		{"gpt-6-luna", 272_000, []string{"none", "low", "medium", "high", "xhigh", "max"}},
		{"gpt-5.6-sol", 272_000, []string{"none", "low", "medium", "high", "xhigh", "max"}},
		{"gpt-5-6-preview", 0, nil},
		{"GPT-5.6-Sol", 272_000, []string{"none", "low", "medium", "high", "xhigh", "max"}},
		{"gpt-5.4-nano", 0, nil},
		{"gpt-6-experimental", 0, nil},
		{"gemini-4-carbon", 200_000, []string{"low", "medium", "high"}},
		{"~google/GEMINI-4-CARBON:latest", 200_000, []string{"low", "medium", "high"}},
		{"gemini-4-neon", 200_000, []string{"low", "medium", "high", "xhigh"}},
		{"google/gemini-helium", 200_000, []string{"low", "medium", "high", "xhigh"}},
		{"~google/GEMINI-4-NEON:latest", 200_000, []string{"low", "medium", "high", "xhigh"}},
		{"gemini-4-hydrogen", 200_000, []string{"low", "medium", "high", "xhigh"}},
		{"~google/GEMINI-4-HYDROGEN:latest", 200_000, []string{"low", "medium", "high", "xhigh"}},
		{"glm-5.4", 1_000_000, []string{"low", "high", "max"}},
		{"glm-5.3", 1_000_000, []string{"low", "high", "max"}},
		{"kimi-k3.1-pro", 1_048_576, []string{"none", "low", "high", "max"}},
		{"kimi-k3", 1_048_576, nil},
		{"deepseek-v4.1-flash", 1_000_000, []string{"none", "low", "high", "max"}},
		{"mistral-5-flash", 1_048_576, []string{"low", "high", "max"}},
		{"mistral-5-nano", 1_048_576, []string{"low", "high", "max"}},
		{"mistral-large-4", 1_048_576, []string{"low", "medium", "high"}},
		{"mistral-small-4", 256_000, []string{"none", "high"}},
		{"grok-4.6", 200_000, nil},
		{"grok-4.7", 200_000, []string{"low", "medium", "high"}},
		{"qwen3.8", 262_144, []string{"none", "low", "medium", "xhigh"}},
		{"inkling-2-small:latest", 1_048_576, []string{"low", "medium", "high", "max"}},
		{"inkling-2-mini:latest", 1_048_576, []string{"none", "low", "medium", "high", "xhigh", "max"}},
		{"some-unknown-model", 0, nil},
		{"", 0, nil},
	}

	for _, tc := range cases {
		m, _ := Find(tc.id)
		got := m.ContextTokens()
		if got != tc.window {
			t.Errorf("Find(%q).ContextTokens() = %d, want %d", tc.id, got, tc.window)
		}
		if !slices.Equal(m.Efforts, tc.efforts) {
			t.Errorf("Find(%q).Efforts = %v, want %v", tc.id, m.Efforts, tc.efforts)
		}
	}

	t.Setenv("WINGMAN_CONTEXT_WINDOW_MODE", "full")
	for id, want := range map[string]int{"gpt-6-astra": 1_050_000, "gpt-6.1-sol": 1_050_000, "gpt-6.1-terra": 1_050_000, "gpt-6-sol": 1_050_000, "gpt-6-luna": 1_050_000, "gpt-5.6-sol": 1_050_000, "grok-4.6": 500_000} {
		m, _ := Find(id)
		if got := m.ContextTokens(); got != want {
			t.Errorf("Find(%q).ContextTokens() with full context mode = %d, want %d", id, got, want)
		}
	}
}

func TestLegacyLargeContextEnvironmentAlias(t *testing.T) {
	t.Setenv("WINGMAN_CONTEXT_WINDOW_MODE", "")
	t.Setenv("WINGMAN_LARGE_CONTEXT", "true")

	m, _ := Find("gpt-5.6-sol")
	if got := m.ContextTokens(); got != 1_050_000 {
		t.Fatalf("legacy WINGMAN_LARGE_CONTEXT window = %d, want 1050000", got)
	}
}
