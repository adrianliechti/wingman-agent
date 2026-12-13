// Package model is the single source of truth for the models wingman serves:
// display name, capability class and token limits. Values are kept in sync
// with the wingman-vscode catalog (src/models.ts).
package model

import (
	"os"
	"slices"
	"strings"
)

// Class buckets models by capability for explicit delegation: large for complex
// tasks, medium for the default selection, and small for utility calls (recaps,
// compaction summaries) and the "fast" model of external agents.
type Class int

const (
	ClassMedium Class = iota
	ClassLarge
	ClassSmall
)

type Model struct {
	ID          string
	Aliases     []string
	Namespace   string
	Name        string
	Description string
	Class       Class

	Input            int
	Output           int
	Context          int
	ContextThreshold int

	Effort    string
	Efforts   []string
	Verbosity string
}

func (m Model) InputTokens() int {
	if m.Input > 0 {
		return m.Input
	}

	if m.Output < m.Context {
		return m.Context - m.Output
	}

	return m.Context
}

func (m Model) OutputTokens() int {
	return m.Output
}

func (m Model) ContextTokens() int {
	context := m.Context
	if context == 0 {
		context = m.Input + m.Output
	}

	if !fullContextWindowEnabled() && m.ContextThreshold > 0 && m.ContextThreshold < context {
		return m.ContextThreshold
	}

	return context
}

func fullContextWindowEnabled() bool {
	if mode := strings.ToLower(strings.TrimSpace(os.Getenv("WINGMAN_CONTEXT_WINDOW_MODE"))); mode != "" {
		return mode == "full"
	}

	// Deprecated compatibility alias for WINGMAN_CONTEXT_WINDOW_MODE=full.
	switch strings.ToLower(strings.TrimSpace(os.Getenv("WINGMAN_LARGE_CONTEXT"))) {
	case "1", "true", "yes", "on":
		return true
	default:
		return false
	}
}

var gptEfforts = []string{"none", "low", "medium", "high", "xhigh"}
var gpt56Efforts = []string{"none", "low", "medium", "high", "xhigh", "max"}
var gpt6SolLunaEfforts = []string{"none", "low", "medium", "high", "xhigh", "max"}
var gptReasoningOnlyEfforts = []string{"low", "medium", "high", "xhigh", "max"}
var gpt61TerraEfforts = []string{"none", "low", "medium", "high", "xhigh", "max"}
var claudeAlwaysThinkingEfforts = []string{"low", "medium", "high", "xhigh", "max"}
var claudeHaiku55Efforts = []string{"none", "low", "medium", "high", "xhigh", "max"}
var qwen38Efforts = []string{"none", "low", "medium", "xhigh"}
var qwen4Efforts = []string{"none", "low", "high", "xhigh"}
var nemotronEfforts = []string{"none", "medium", "high"}
var nemotron3SuperEfforts = []string{"none", "low", "high"}
var nemotronThinkingEfforts = []string{"none", "high"}
var gemini4Efforts = []string{"low", "medium", "high"}
var gemini4NeonHydrogenEfforts = []string{"low", "medium", "high", "xhigh"}

// The gateway rejects none; medium and xhigh measured like low and high.
var glmEfforts = []string{"low", "high", "max"}

// Models is the picker order. Each provider lists the newest numbered
// generation first, then large, medium, and small models within each generation.
var Models = []Model{
	// OpenAI

	{
		ID:        "gpt-6.3-astra",
		Namespace: "openai",
		Name:      "GPT 6.3 Astra",
		Class:     ClassLarge,

		Output:           128_000,
		Context:          1_050_000,
		ContextThreshold: 272_000,

		Effort:    "low",
		Efforts:   gptReasoningOnlyEfforts,
		Verbosity: "low",
	},

	{
		ID:        "gpt-6.2-astra",
		Namespace: "openai",
		Name:      "GPT 6.2 Astra",
		Class:     ClassLarge,

		Output:           128_000,
		Context:          1_050_000,
		ContextThreshold: 272_000,

		Effort:    "low",
		Efforts:   gptReasoningOnlyEfforts,
		Verbosity: "low",
	},
	{
		ID:        "gpt-6.2-sol",
		Namespace: "openai",
		Name:      "GPT 6.2 Sol",
		Class:     ClassMedium,

		Output:           128_000,
		Context:          1_050_000,
		ContextThreshold: 272_000,

		Effort:    "low",
		Efforts:   gptReasoningOnlyEfforts,
		Verbosity: "low",
	},

	{
		ID:        "gpt-6.1-sol",
		Namespace: "openai",
		Name:      "GPT 6.1 Sol",
		Class:     ClassMedium,

		Output:           128000,
		Context:          1050000,
		ContextThreshold: 272_000,

		Effort:    "low",
		Efforts:   gptReasoningOnlyEfforts,
		Verbosity: "low",
	},
	{
		ID:        "gpt-6.1-terra",
		Namespace: "openai",
		Name:      "GPT 6.1 Terra",
		Class:     ClassMedium,

		Output:           128000,
		Context:          1050000,
		ContextThreshold: 272_000,

		Efforts:   gpt61TerraEfforts,
		Verbosity: "low",
	},

	{
		ID:        "gpt-6-astra",
		Namespace: "openai",
		Name:      "GPT 6 Astra",
		Class:     ClassLarge,

		Output:           128000,
		Context:          1050000,
		ContextThreshold: 272_000,

		Effort:    "low",
		Efforts:   gptReasoningOnlyEfforts,
		Verbosity: "low",
	},
	{
		ID:        "gpt-6-sol",
		Namespace: "openai",
		Name:      "GPT 6 Sol",
		Class:     ClassMedium,

		Output:           128000,
		Context:          1050000,
		ContextThreshold: 272_000,

		Efforts:   gpt6SolLunaEfforts,
		Verbosity: "low",
	},
	{
		ID:        "gpt-6-luna",
		Namespace: "openai",
		Name:      "GPT 6 Luna",
		Class:     ClassSmall,

		Output:           128000,
		Context:          1050000,
		ContextThreshold: 272_000,

		Efforts:   gpt6SolLunaEfforts,
		Verbosity: "low",
	},

	{
		ID:        "gpt-5.6-sol",
		Aliases:   []string{"gpt-5.6"},
		Namespace: "openai",
		Name:      "GPT 5.6 Sol",
		Class:     ClassLarge,

		Output:           128000,
		Context:          1050000,
		ContextThreshold: 272_000,

		Efforts: gpt56Efforts,
	},
	{
		ID:        "gpt-5.6-terra",
		Namespace: "openai",
		Name:      "GPT 5.6 Terra",
		Class:     ClassMedium,

		Output:           128000,
		Context:          1050000,
		ContextThreshold: 272_000,

		Efforts: gpt56Efforts,
	},
	{
		ID:        "gpt-5.6-luna",
		Namespace: "openai",
		Name:      "GPT 5.6 Luna",
		Class:     ClassSmall,

		Output:           128000,
		Context:          1050000,
		ContextThreshold: 272_000,

		Efforts: gpt56Efforts,
	},

	{
		ID:        "gpt-5.5",
		Namespace: "openai",
		Name:      "GPT 5.5",
		Class:     ClassMedium,

		Output:           128000,
		Context:          1050000,
		ContextThreshold: 272_000,

		Efforts: gptEfforts,
	},

	{
		ID:        "gpt-5.4",
		Namespace: "openai",
		Name:      "GPT 5.4",
		Class:     ClassMedium,

		Output:           128000,
		Context:          1050000,
		ContextThreshold: 272_000,

		Efforts: gptEfforts,
	},
	{
		ID:        "gpt-5.4-mini",
		Namespace: "openai",
		Name:      "GPT 5.4 Mini",
		Class:     ClassSmall,

		Output:  128000,
		Context: 400000,

		Efforts: gptEfforts,
	},

	{
		ID:        "gpt-5.3-codex",
		Namespace: "openai",
		Name:      "GPT 5.3 Codex",
		Class:     ClassMedium,

		Output:  128000,
		Context: 400000,

		Efforts: gptEfforts,
	},
	{
		ID:        "gpt-5.3-codex-spark",
		Namespace: "openai",
		Name:      "GPT 5.3 Codex Spark",
		Class:     ClassSmall,

		Output:  32000,
		Context: 128000,

		Efforts: gptEfforts,
	},

	{
		ID:        "gpt-5.2-codex",
		Namespace: "openai",
		Name:      "GPT 5.2 Codex",
		Class:     ClassMedium,

		Output:  128000,
		Context: 400000,

		Efforts: gptEfforts,
	},
	{
		ID:        "gpt-5.2",
		Namespace: "openai",
		Name:      "GPT 5.2",
		Class:     ClassMedium,

		Output:  128000,
		Context: 400000,

		Efforts: gptEfforts,
	},

	{
		ID:        "gpt-5.1-codex-max",
		Namespace: "openai",
		Name:      "GPT 5.1 Codex Max",
		Class:     ClassMedium,

		Output:  128000,
		Context: 400000,

		Efforts: gptEfforts,
	},
	{
		ID:        "gpt-5.1-codex",
		Namespace: "openai",
		Name:      "GPT 5.1 Codex",
		Class:     ClassMedium,

		Output:  128000,
		Context: 400000,

		Efforts: gptEfforts,
	},
	{
		ID:        "gpt-5.1",
		Namespace: "openai",
		Name:      "GPT 5.1",
		Class:     ClassMedium,

		Output:  128000,
		Context: 400000,

		Efforts: gptEfforts,
	},
	{
		ID:        "gpt-5.1-codex-mini",
		Namespace: "openai",
		Name:      "GPT 5.1 Codex Mini",
		Class:     ClassSmall,

		Output:  128000,
		Context: 400000,

		Efforts: gptEfforts,
	},

	{
		ID:        "gpt-5-codex",
		Namespace: "openai",
		Name:      "GPT 5 Codex",
		Class:     ClassMedium,

		Output:  128000,
		Context: 400000,

		Efforts: gptEfforts,
	},
	{
		ID:        "gpt-5",
		Namespace: "openai",
		Name:      "GPT 5",
		Class:     ClassMedium,

		Output:  128000,
		Context: 400000,

		Efforts: gptEfforts,
	},
	{
		ID:        "gpt-5-mini",
		Namespace: "openai",
		Name:      "GPT 5 Mini",
		Class:     ClassSmall,

		Output:  128000,
		Context: 400000,

		Efforts: gptEfforts,
	},

	// Anthropic

	{
		ID:        "claude-opus-5-5",
		Namespace: "anthropic",
		Name:      "Claude Opus 5.5",
		Class:     ClassLarge,

		Output:  128000,
		Context: 1000000,

		// Thinking cannot be disabled on Opus 5.5, so "none" is not offered.
		Efforts: claudeAlwaysThinkingEfforts,
	},
	{
		ID:        "claude-sonnet-5-5",
		Namespace: "anthropic",
		Name:      "Claude Sonnet 5.5",
		Class:     ClassMedium,

		Output:  128000,
		Context: 1000000,

		// Thinking cannot be disabled on Sonnet 5.5, so "none" is not offered.
		Efforts: claudeAlwaysThinkingEfforts,
	},
	{
		ID:        "claude-haiku-5-5",
		Namespace: "anthropic",
		Name:      "Claude Haiku 5.5",
		Class:     ClassSmall,

		Output:  128000,
		Context: 1000000,

		// Adaptive thinking is the default; disabling it is also supported.
		Efforts: claudeHaiku55Efforts,
	},

	{
		ID:        "claude-fable-5-2",
		Namespace: "anthropic",
		Name:      "Claude Fable 5.2",
		Class:     ClassLarge,

		Output:  128000,
		Context: 1000000,

		Efforts: claudeAlwaysThinkingEfforts,
	},

	{
		ID:        "claude-fable-5-1",
		Namespace: "anthropic",
		Name:      "Claude Fable 5.1",
		Class:     ClassLarge,

		Output:  128000,
		Context: 1000000,

		Efforts: claudeAlwaysThinkingEfforts,
	},
	{
		ID:        "claude-mythos-5-1",
		Namespace: "anthropic",
		Name:      "Claude Mythos 5.1",
		Class:     ClassLarge,

		Output:  128000,
		Context: 1000000,

		Efforts: claudeAlwaysThinkingEfforts,
	},

	{
		ID:        "claude-opus-5",
		Namespace: "anthropic",
		Name:      "Claude Opus 5",
		Class:     ClassLarge,

		Output:  128000,
		Context: 1000000,
	},
	{
		ID:        "claude-fable-5",
		Namespace: "anthropic",
		Name:      "Claude Fable 5",
		Class:     ClassLarge,

		Output:  128000,
		Context: 1000000,

		Efforts: claudeAlwaysThinkingEfforts,
	},
	{
		ID:        "claude-mythos-5",
		Namespace: "anthropic",
		Name:      "Claude Mythos 5",
		Class:     ClassLarge,

		Output:  128000,
		Context: 1000000,

		Efforts: claudeAlwaysThinkingEfforts,
	},
	{
		ID:        "claude-sonnet-5",
		Namespace: "anthropic",
		Name:      "Claude Sonnet 5",
		Class:     ClassMedium,

		Output:  128000,
		Context: 1000000,
	},

	{
		ID:        "claude-opus-4-8",
		Namespace: "anthropic",
		Name:      "Claude Opus 4.8",
		Class:     ClassLarge,

		Output:  128000,
		Context: 1000000,
	},

	{
		ID:        "claude-opus-4-7",
		Namespace: "anthropic",
		Name:      "Claude Opus 4.7",
		Class:     ClassLarge,

		Output:  128000,
		Context: 1000000,
	},

	{
		ID:        "claude-opus-4-6",
		Namespace: "anthropic",
		Name:      "Claude Opus 4.6",
		Class:     ClassLarge,

		Output:  128000,
		Context: 1000000,
	},
	{
		ID:        "claude-sonnet-4-6",
		Namespace: "anthropic",
		Name:      "Claude Sonnet 4.6",
		Class:     ClassMedium,

		Output:  128000,
		Context: 1000000,
	},

	{
		ID:        "claude-opus-4-5",
		Namespace: "anthropic",
		Name:      "Claude Opus 4.5",
		Class:     ClassLarge,

		Output:  64000,
		Context: 200000,
	},
	{
		ID:        "claude-sonnet-4-5",
		Namespace: "anthropic",
		Name:      "Claude Sonnet 4.5",
		Class:     ClassMedium,

		Output:  64000,
		Context: 200000,
	},
	{
		ID:        "claude-haiku-4-5",
		Namespace: "anthropic",
		Name:      "Claude Haiku 4.5",
		Class:     ClassSmall,

		Output:  64000,
		Context: 200000,
	},

	// Google

	{
		ID:        "gemini-4-carbon",
		Namespace: "google",
		Name:      "Gemini 4 Carbon",
		Class:     ClassLarge,

		// Input, thinking, and output share one window.
		Context:          1048576,
		Output:           65536,
		ContextThreshold: 200_000,

		Efforts: gemini4Efforts,
	},
	{
		ID:        "gemini-4-argon",
		Namespace: "google",
		Name:      "Gemini 4 Argon",
		Class:     ClassLarge,

		// Input, thinking, and output share one window.
		Context:          1048576,
		Output:           65536,
		ContextThreshold: 200_000,

		Efforts: gemini4Efforts,
	},
	{
		ID:        "gemini-4-neon",
		Namespace: "google",
		Name:      "Gemini 4 Neon",
		Class:     ClassMedium,

		// Input, thinking, and output share one window.
		Context:          1048576,
		Output:           65536,
		ContextThreshold: 200_000,

		Efforts: gemini4NeonHydrogenEfforts,
	},
	{
		ID:        "gemini-4-hydrogen",
		Namespace: "google",
		Name:      "Gemini 4 Hydrogen",
		Class:     ClassMedium,

		// Input, thinking, and output share one window.
		Context:          1048576,
		Output:           65536,
		ContextThreshold: 200_000,

		Efforts: gemini4NeonHydrogenEfforts,
	},

	{
		ID:        "gemini-3.8-flash",
		Namespace: "google",
		Name:      "Gemini 3.8 Flash",
		Class:     ClassMedium,

		Input:            1048576,
		Output:           65536,
		ContextThreshold: 200_000,
	},

	{
		ID:        "gemini-3.7-flash",
		Namespace: "google",
		Name:      "Gemini 3.7 Flash",
		Class:     ClassMedium,

		Input:            1048576,
		Output:           65536,
		ContextThreshold: 200_000,
	},

	{
		ID:        "gemini-3.6-flash",
		Namespace: "google",
		Name:      "Gemini 3.6 Flash",
		Class:     ClassMedium,

		Input:            1048576,
		Output:           65536,
		ContextThreshold: 200_000,
	},

	{
		ID:        "gemini-3.5-flash",
		Aliases:   []string{"gemini-3-flash-preview"},
		Namespace: "google",
		Name:      "Gemini 3.5 Flash",
		Class:     ClassMedium,

		Input:            1048576,
		Output:           65536,
		ContextThreshold: 200_000,
	},
	{
		ID:        "gemini-3.5-flash-lite",
		Namespace: "google",
		Name:      "Gemini 3.5 Flash Lite",
		Class:     ClassSmall,

		Input:            1048576,
		Output:           65536,
		ContextThreshold: 200_000,
	},

	{
		ID:        "gemini-3.1-pro",
		Aliases:   []string{"gemini-3.1-pro-preview"},
		Namespace: "google",
		Name:      "Gemini 3.1 Pro",
		Class:     ClassLarge,

		Input:            1048576,
		Output:           65536,
		ContextThreshold: 200_000,
	},
	{
		ID:        "gemini-3.1-flash-lite",
		Namespace: "google",
		Name:      "Gemini 3.1 Flash Lite",
		Class:     ClassSmall,

		Input:            1048576,
		Output:           65536,
		ContextThreshold: 200_000,
	},

	// Z.ai

	{
		ID:        "glm-5.3",
		Namespace: "z-ai",
		Name:      "GLM 5.3",
		Class:     ClassMedium,

		Output:  131072,
		Context: 1000000,

		Efforts: glmEfforts,
	},
	{
		ID:        "glm-5.3-flash",
		Namespace: "z-ai",
		Name:      "GLM 5.3 Flash",
		Class:     ClassSmall,

		Output:  131072,
		Context: 1000000,

		Efforts: glmEfforts,
	},

	{
		ID:        "glm-5.2",
		Namespace: "z-ai",
		Name:      "GLM 5.2",
		Class:     ClassMedium,

		Output:  131072,
		Context: 1000000,

		Efforts: glmEfforts,
	},

	// DeepSeek

	{
		ID:        "deepseek-v4.1-flash",
		Aliases:   []string{"deepseek-flash", "deepseek-v4.1-flash-1017"},
		Namespace: "deepseek",
		Name:      "DeepSeek V4.1 Flash",
		Class:     ClassSmall,

		Output:  384000,
		Context: 1000000,
	},

	{
		ID:        "deepseek-v4-pro",
		Aliases:   []string{"deepseek-v4-pro-0813"},
		Namespace: "deepseek",
		Name:      "DeepSeek V4 Pro",
		Class:     ClassLarge,

		Output:  384000,
		Context: 1000000,
	},
	{
		ID:        "deepseek-v4-flash-0731",
		Namespace: "deepseek",
		Name:      "DeepSeek V4 Flash 0731",
		Class:     ClassSmall,

		Output:  384000,
		Context: 1000000,
	},
	{
		ID:        "deepseek-v4-flash",
		Namespace: "deepseek",
		Name:      "DeepSeek V4 Flash",
		Class:     ClassSmall,

		Output:  384000,
		Context: 1000000,
	},

	// Mistral

	{
		ID:        "mistral-large-4",
		Aliases:   []string{"mistral-large-4-0"},
		Namespace: "mistralai",
		Name:      "Mistral Large 4",
		Class:     ClassLarge,

		Output:  262144,
		Context: 1048576,
	},
	{
		ID:        "mistral-small",
		Aliases:   []string{"mistral-small-latest", "mistral-small-2603"},
		Namespace: "mistralai",
		Name:      "Mistral Small 4",
		Class:     ClassSmall,

		Output:  256000,
		Context: 256000,
	},

	{
		ID:        "mistral-medium",
		Aliases:   []string{"mistral-medium-latest", "mistral-medium-2604"},
		Namespace: "mistralai",
		Name:      "Mistral Medium 3.5",
		Class:     ClassMedium,

		Output:  262144,
		Context: 262144,
	},

	// Moonshot

	{
		ID:        "kimi-k3",
		Namespace: "moonshotai",
		Name:      "Kimi K3",
		Class:     ClassLarge,

		Output:  131072,
		Context: 1048576,
	},

	// MiniMax

	{
		ID:        "minimax-m3",
		Namespace: "minimax",
		Name:      "MiniMax M3",
		Class:     ClassLarge,

		Output:           128000,
		Context:          1000000,
		ContextThreshold: 512_000,
	},

	// xAI

	{
		ID:        "grok-4.7",
		Namespace: "x-ai",
		Name:      "Grok 4.7",
		Class:     ClassLarge,

		Output:           500000,
		Context:          500000,
		ContextThreshold: 200_000,
	},

	{
		ID:        "grok-4.6",
		Namespace: "x-ai",
		Name:      "Grok 4.6",
		Class:     ClassLarge,

		Output:           500000,
		Context:          500000,
		ContextThreshold: 200_000,
	},

	// Alibaba

	{
		ID:        "qwen4-max",
		Namespace: "qwen",
		Name:      "Qwen 4 Max",
		Class:     ClassLarge,

		Output:  131_072,
		Context: 1_000_000,

		Efforts: qwen4Efforts,
	},
	{
		ID:        "qwen4-35b-a3b",
		Aliases:   []string{"qwen4-35b"},
		Namespace: "qwen",
		Name:      "Qwen4 35B",
		Class:     ClassSmall,

		Output:  131_072,
		Context: 1_000_000,

		Efforts: qwen4Efforts,
	},
	{
		ID:        "qwen3.8-max",
		Aliases:   []string{"qwen3.8-2.4t-a95b", "qwen3.8-max-0902"},
		Namespace: "qwen",
		Name:      "Qwen 3.8 Max",
		Class:     ClassLarge,

		Output:  131072,
		Context: 1000000,
	},
	{
		ID:        "qwen3.8",
		Aliases:   []string{"qwen3.8-27b"},
		Namespace: "qwen",
		Name:      "Qwen 3.8",
		Class:     ClassMedium,

		Output:  65536,
		Context: 262144,

		Efforts: qwen38Efforts,
	},
	{
		ID:        "qwen3.8-flash",
		Namespace: "qwen",
		Name:      "Qwen 3.8 Flash",
		Class:     ClassSmall,

		Output:  131072,
		Context: 1000000,
	},

	{
		ID:        "qwen3.7-max",
		Namespace: "qwen",
		Name:      "Qwen 3.7 Max",
		Class:     ClassLarge,

		Output:  65536,
		Context: 1000000,
	},
	{
		ID:        "qwen3.7-plus",
		Aliases:   []string{"qwen3.7"},
		Namespace: "qwen",
		Name:      "Qwen 3.7 Plus",
		Class:     ClassMedium,

		Output:  65536,
		Context: 1000000,
	},

	{
		ID:        "qwen3.5-plus",
		Aliases:   []string{"qwen3.5"},
		Namespace: "qwen",
		Name:      "Qwen 3.5",
		Class:     ClassMedium,

		Output:  65536,
		Context: 1000000,
	},

	// NVIDIA

	{
		ID:        "nemotron-3.5-super",
		Aliases:   []string{"nemotron-3.5-super-vl", "nemotron-3.5-super-vl-120b-a12b", "nvidia-nemotron-3.5-super-vl-120b-a12b-nvfp4", "nvidia-nemotron-3.5-super-vl-120b-a12b-bf16"},
		Namespace: "nvidia",
		Name:      "Nemotron 3.5 Super",
		Class:     ClassMedium,

		Output:  65536,
		Context: 262144,

		Efforts: nemotronEfforts,
	},
	{
		ID:        "nemotron-3.5-bolt",
		Aliases:   []string{"nemotron-3.5-bolt-74b-a9b", "nvidia-nemotron-3.5-bolt-74b-a9b-24gb", "nvidia-nemotron-3.5-bolt-74b-a9b-bf16"},
		Namespace: "nvidia",
		Name:      "Nemotron 3.5 Bolt",
		Class:     ClassMedium,

		Output:  65536,
		Context: 262144,

		Efforts: nemotronEfforts,
	},
	{
		ID:        "nemotron-3.5-lightning",
		Aliases:   []string{"nemotron-3.5-lightning-30b-a3b", "nvidia-nemotron-3.5-lightning-30b-a3b-nvfp4", "nvidia-nemotron-3.5-lightning-30b-a3b-bf16"},
		Namespace: "nvidia",
		Name:      "Nemotron 3.5 Lightning",
		Class:     ClassSmall,

		Output:  65536,
		Context: 262144,

		Efforts: nemotronThinkingEfforts,
	},

	{
		ID:        "nemotron-3-ultra",
		Aliases:   []string{"nemotron-3-ultra-550b-a55b", "nvidia-nemotron-3-ultra-550b-a55b-nvfp4", "nvidia-nemotron-3-ultra-550b-a55b-bf16"},
		Namespace: "nvidia",
		Name:      "Nemotron 3 Ultra",
		Class:     ClassLarge,

		Output: 65536,
		// The weights support 1M, but NVIDIA's recipes and OpenRouter serve
		// 256K; WINGMAN_CONTEXT_WINDOW covers larger deployments.
		Context: 262144,

		Efforts: nemotronEfforts,
	},
	{
		ID:        "nemotron-3-super",
		Aliases:   []string{"nemotron-3-super-120b-a12b", "nvidia-nemotron-3-super-120b-a12b-fp8", "nvidia-nemotron-3-super-120b-a12b-nvfp4", "nvidia-nemotron-3-super-120b-a12b-bf16"},
		Namespace: "nvidia",
		Name:      "Nemotron 3 Super",
		Class:     ClassMedium,

		Output:  65536,
		Context: 262144,

		Efforts: nemotron3SuperEfforts,
	},
	{
		ID: "nemotron-3-nano",
		// Ollama serves both sizes under this name (`:30b`, `:4b`).
		Aliases:   []string{"nemotron-3-nano-30b-a3b", "nemotron-3-nano-4b", "nvidia-nemotron-3-nano-30b-a3b-fp8", "nvidia-nemotron-3-nano-30b-a3b-nvfp4", "nvidia-nemotron-3-nano-30b-a3b-bf16", "nvidia-nemotron-3-nano-4b-fp8", "nvidia-nemotron-3-nano-4b-bf16"},
		Namespace: "nvidia",
		Name:      "Nemotron 3 Nano",
		Class:     ClassSmall,

		Output:  65536,
		Context: 262144,

		Efforts: nemotronThinkingEfforts,
	},

	// Thinking Machines
	// Reserve 128K of each shared window for output, as in wingman-vscode.

	{
		ID:        "inkling-2-small",
		Namespace: "thinkingmachines",
		Name:      "Inkling 2 Small",
		Class:     ClassSmall,

		Output:  131_072,
		Context: 1_048_576,

		Efforts: []string{"low", "medium", "high", "max"},
	},
	{
		ID:        "inkling-2-mini",
		Namespace: "thinkingmachines",
		Name:      "Inkling 2 Mini",
		Class:     ClassSmall,

		Output:  131_072,
		Context: 1_048_576,

		Efforts: []string{"none", "low", "medium", "high", "xhigh", "max"},
	},

	// Microsoft
	// Reserve Wingman's usual 64K output budget within each shared window.

	{
		ID:        "mai-cyber-2-flash",
		Namespace: "microsoft",
		Name:      "MAI Cyber 2 Flash",
		Class:     ClassMedium,

		Output:  64_000,
		Context: 1_000_000,
	},

	{
		ID:        "mai-cyber-1.1-flash",
		Namespace: "microsoft",
		Name:      "MAI Cyber 1.1 Flash",
		Class:     ClassMedium,

		Output:  64_000,
		Context: 256_000,
	},

	{
		ID:        "mai-cyber-1-flash",
		Namespace: "microsoft",
		Name:      "MAI Cyber 1 Flash",
		Class:     ClassMedium,

		Output:  64_000,
		Context: 256_000,
	},

	// Wingman

	{
		ID:        "wingman",
		Namespace: "wingman",
		Name:      "Wingman",
		Class:     ClassMedium,

		Output:  128_000,
		Context: 400_000,
	},
	{
		ID:        "wingman-cyber",
		Namespace: "wingman",
		Name:      "Wingman Cyber",
		Class:     ClassMedium,

		Output:  128_000,
		Context: 400_000,
	},
	{
		ID:        "wingman-mini",
		Namespace: "wingman",
		Name:      "Wingman Mini",
		Class:     ClassSmall,

		Output:  128_000,
		Context: 400_000,
	},
}

// Available returns the catalog entries a backend serves, in preference order
// and with each ID resolved to the alias the backend accepts. A nil map means
// availability is unknown and every model is returned.
func Available(available map[string]bool) []Model {
	if available == nil {
		return slices.Clone(Models)
	}

	ids := make([]string, 0, len(available))
	for id, enabled := range available {
		if enabled {
			ids = append(ids, id)
		}
	}
	slices.Sort(ids)

	resolved := make(map[int]string)
	for _, id := range ids {
		if index := find(id); index >= 0 {
			resolved[index] = id
		}
	}

	out := make([]Model, 0, len(resolved))
	for index, m := range Models {
		if id, ok := resolved[index]; ok {
			m.ID = id
			out = append(out, m)
		}
	}

	return out
}

func Find(id string) (Model, bool) {
	index := find(id)
	if index < 0 {
		return Model{}, false
	}
	m := Models[index]
	m.ID = id
	return m, true
}

// CanonicalID resolves known aliases, provider prefixes, and deployment tags
// to their catalog ID. Unknown IDs are returned unchanged.
func CanonicalID(id string) string {
	if index := find(id); index >= 0 {
		return Models[index].ID
	}
	return id
}

func splitID(id string) (string, string) {
	namespace := ""
	if prefix, suffix, ok := strings.Cut(id, "/"); ok {
		namespace = strings.TrimPrefix(prefix, "~")
		id = suffix
	}
	id, _, _ = strings.Cut(id, ":")
	return namespace, id
}

func find(id string) int {
	namespace, name := splitID(id)
	for index, m := range Models {
		if namespace != "" && !strings.EqualFold(m.Namespace, namespace) {
			continue
		}
		if strings.EqualFold(name, m.ID) || slices.ContainsFunc(m.Aliases, func(alias string) bool {
			return strings.EqualFold(name, alias)
		}) {
			return index
		}
	}
	return -1
}

func Normalize(id string) string {
	return strings.ReplaceAll(strings.ToLower(id), ".", "-")
}

func Name(id string) string {
	if m, ok := Find(id); ok {
		return m.Name
	}

	return id
}

// Family groups models by vendor line (claude, gpt, glm, …) so automatic
// selection stays within one family when possible: switching families
// mid-session drops encrypted reasoning state.
func Family(id string) string {
	_, id = splitID(CanonicalID(id))
	id = strings.ToLower(id)

	if i := strings.IndexAny(id, "-."); i > 0 {
		return id[:i]
	}

	return id
}

// ClassOf reports the class of a model, falling back to naming markers for
// ids the catalog does not know (external agents report their own models).
func ClassOf(id string) Class {
	if m, ok := Find(id); ok {
		return m.Class
	}

	id = strings.ToLower(id)

	for _, marker := range []string{"haiku", "luna", "flash", "mini", "nano", "spark"} {
		if strings.Contains(id, marker) {
			return ClassSmall
		}
	}

	for _, marker := range []string{"opus", "-sol", "fable", "mythos", "-pro", "-max"} {
		if strings.Contains(id, marker) {
			return ClassLarge
		}
	}

	return ClassMedium
}
