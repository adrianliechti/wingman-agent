// Package model defines the model picker, provider capabilities and
// model-specific defaults used by Wingman.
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

	// AgentPrompt names a shared instructions template for models whose ID
	// doesn't already match the template's directory. It never limits tools.
	AgentPrompt string `json:"-"`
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

		Effort:    "medium",
		Efforts:   []string{"low", "medium", "high", "xhigh", "max"},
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
		Efforts:   []string{"low", "medium", "high", "xhigh", "max"},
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
		Efforts:   []string{"low", "medium", "high", "xhigh", "max"},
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
		Efforts:   []string{"low", "medium", "high", "xhigh", "max"},
		Verbosity: "low",
	},
	{
		ID:          "gpt-6.1-terra",
		Namespace:   "openai",
		Name:        "GPT 6.1 Terra",
		Class:       ClassMedium,
		AgentPrompt: "gpt-6-astra",

		Output:           128000,
		Context:          1050000,
		ContextThreshold: 272_000,

		Effort:    "low",
		Efforts:   []string{"none", "low", "medium", "high", "xhigh", "max"},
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

		Effort:    "medium",
		Efforts:   []string{"low", "medium", "high", "xhigh", "max"},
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

		Effort:    "medium",
		Efforts:   []string{"none", "low", "medium", "high", "xhigh", "max"},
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

		Effort:    "medium",
		Efforts:   []string{"none", "low", "medium", "high", "xhigh", "max"},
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

		Effort:  "low",
		Efforts: []string{"none", "low", "medium", "high", "xhigh", "max"},
	},
	{
		ID:        "gpt-5.6-terra",
		Namespace: "openai",
		Name:      "GPT 5.6 Terra",
		Class:     ClassMedium,

		Output:           128000,
		Context:          1050000,
		ContextThreshold: 272_000,

		Effort:  "medium",
		Efforts: []string{"none", "low", "medium", "high", "xhigh", "max"},
	},
	{
		ID:        "gpt-5.6-luna",
		Namespace: "openai",
		Name:      "GPT 5.6 Luna",
		Class:     ClassSmall,

		Output:           128000,
		Context:          1050000,
		ContextThreshold: 272_000,

		Effort:  "medium",
		Efforts: []string{"none", "low", "medium", "high", "xhigh", "max"},
	},

	// Anthropic

	{
		ID:          "claude-sonnet-5-6",
		Aliases:     []string{"claude-sonnet-5.6"},
		Namespace:   "anthropic",
		Name:        "Claude Sonnet 5.6",
		Class:       ClassMedium,
		AgentPrompt: "claude-lean",

		Output:  128_000,
		Context: 1_000_000,

		Effort:  "medium",
		Efforts: []string{"low", "medium", "high", "xhigh", "max"},
	},
	{
		ID:          "claude-opus-5-5",
		Aliases:     []string{"claude-opus-5.5"},
		Namespace:   "anthropic",
		Name:        "Claude Opus 5.5",
		Class:       ClassLarge,
		AgentPrompt: "claude-lean",

		Output:  128000,
		Context: 1000000,

		// Thinking cannot be disabled on Opus 5.5, so "none" is not offered.
		Effort:  "medium",
		Efforts: []string{"low", "medium", "high", "xhigh", "max"},
	},
	{
		ID:          "claude-sonnet-5-5",
		Aliases:     []string{"claude-sonnet-5.5"},
		Namespace:   "anthropic",
		Name:        "Claude Sonnet 5.5",
		Class:       ClassMedium,
		AgentPrompt: "claude-lean",

		Output:  128000,
		Context: 1000000,

		// Thinking cannot be disabled on Sonnet 5.5, so "none" is not offered.
		Effort:  "medium",
		Efforts: []string{"low", "medium", "high", "xhigh", "max"},
	},
	{
		ID:        "claude-haiku-5-5",
		Aliases:   []string{"claude-haiku-5.5"},
		Namespace: "anthropic",
		Name:      "Claude Haiku 5.5",
		Class:     ClassSmall,

		Output:  128000,
		Context: 1000000,

		// Adaptive thinking is the default; disabling it is also supported.
		Effort:  "medium",
		Efforts: []string{"none", "low", "medium", "high", "xhigh", "max"},
	},

	{
		ID:        "claude-fable-5-2",
		Aliases:   []string{"claude-fable-5.2"},
		Namespace: "anthropic",
		Name:      "Claude Fable 5.2",
		Class:     ClassLarge,

		Output:  128000,
		Context: 1000000,

		Effort:  "medium",
		Efforts: []string{"low", "medium", "high", "xhigh", "max"},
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

		Effort:  "medium",
		Efforts: []string{"low", "medium", "high"},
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

		Effort:  "medium",
		Efforts: []string{"low", "medium", "high", "xhigh"},
	},
	{
		ID:        "gemini-helium",
		Aliases:   []string{"gemini-helium-latest"},
		Namespace: "google",
		Name:      "Gemini Helium",
		Class:     ClassMedium,

		Context:          1_048_576,
		Output:           65_536,
		ContextThreshold: 200_000,

		Effort:  "medium",
		Efforts: []string{"low", "medium", "high", "xhigh"},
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

		Effort:  "medium",
		Efforts: []string{"low", "medium", "high", "xhigh"},
	},

	// Z.ai

	{
		ID:        "glm-5.4",
		Namespace: "z-ai",
		Name:      "GLM 5.4",
		Class:     ClassMedium,

		Output:  131072,
		Context: 1000000,

		Efforts: []string{"low", "high", "max"},
	},

	{
		ID:        "glm-5.3",
		Namespace: "z-ai",
		Name:      "GLM 5.3",
		Class:     ClassMedium,

		Output:  131072,
		Context: 1000000,

		Efforts: []string{"low", "high", "max"},
	},
	{
		ID:        "glm-5.3-flash",
		Namespace: "z-ai",
		Name:      "GLM 5.3 Flash",
		Class:     ClassSmall,

		Output:  131072,
		Context: 1000000,

		Efforts: []string{"low", "high", "max"},
	},

	// DeepSeek

	{
		ID:        "deepseek-v4.1-flash",
		Aliases:   []string{"deepseek-flash", "deepseek-flash-latest", "deepseek-v4.1-flash-1017", "deepseek-v4.1-flash-1214"},
		Namespace: "deepseek",
		Name:      "DeepSeek V4.1 Flash",
		Class:     ClassSmall,

		Output:  384000,
		Context: 1000000,

		Efforts: []string{"none", "low", "high", "max"},
	},

	// Mistral

	{
		ID:        "mistral-5-flash",
		Namespace: "mistralai",
		Name:      "Mistral 5 Flash",
		Class:     ClassMedium,

		Output:  262_144,
		Context: 1_048_576,

		Efforts: []string{"low", "high", "max"},
	},
	{
		ID:        "mistral-5-nano",
		Namespace: "mistralai",
		Name:      "Mistral 5 Nano",
		Class:     ClassSmall,

		Output:  262_144,
		Context: 1_048_576,

		Efforts: []string{"low", "high", "max"},
	},

	{
		ID:        "mistral-large-4",
		Aliases:   []string{"mistral-large-4-0"},
		Namespace: "mistralai",
		Name:      "Mistral Large 4",
		Class:     ClassLarge,

		Output:  262144,
		Context: 1048576,

		Efforts: []string{"low", "medium", "high"},
	},
	{
		ID:        "mistral-small-4",
		Aliases:   []string{"mistral-small-2603"},
		Namespace: "mistralai",
		Name:      "Mistral Small 4",
		Class:     ClassSmall,

		Output:  256000,
		Context: 256000,

		Efforts: []string{"none", "high"},
	},

	// Moonshot

	{
		ID:        "kimi-k3.1-pro",
		Namespace: "moonshotai",
		Name:      "Kimi K3.1 Pro",
		Class:     ClassLarge,

		Output:  131072,
		Context: 1048576,

		Efforts: []string{"none", "low", "high", "max"},
	},

	{
		ID:        "kimi-k3",
		Namespace: "moonshotai",
		Name:      "Kimi K3",
		Class:     ClassLarge,

		Output:  131072,
		Context: 1048576,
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

		Efforts: []string{"low", "medium", "high"},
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

		Efforts: []string{"none", "low", "high", "xhigh"},
	},
	{
		ID:        "qwen4-35b-a3b",
		Aliases:   []string{"qwen4-35b"},
		Namespace: "qwen",
		Name:      "Qwen4 35B",
		Class:     ClassSmall,

		Output:  131_072,
		Context: 1_000_000,

		Efforts: []string{"none", "low", "high", "xhigh"},
	},

	{
		ID:        "qwen3.8",
		Aliases:   []string{"qwen3.8-27b"},
		Namespace: "qwen",
		Name:      "Qwen 3.8",
		Class:     ClassMedium,

		Output:  65536,
		Context: 262144,

		Efforts: []string{"none", "low", "medium", "xhigh"},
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

		Efforts: []string{"none", "medium", "high"},
	},
	{
		ID:        "nemotron-3.5-bolt",
		Aliases:   []string{"nemotron-3.5-bolt-74b-a9b", "nvidia-nemotron-3.5-bolt-74b-a9b-24gb", "nvidia-nemotron-3.5-bolt-74b-a9b-bf16"},
		Namespace: "nvidia",
		Name:      "Nemotron 3.5 Bolt",
		Class:     ClassMedium,

		Output:  65536,
		Context: 262144,

		Efforts: []string{"none", "medium", "high"},
	},
	{
		ID:        "nemotron-3.5-lightning",
		Aliases:   []string{"nemotron-3.5-lightning-30b-a3b", "nvidia-nemotron-3.5-lightning-30b-a3b-nvfp4", "nvidia-nemotron-3.5-lightning-30b-a3b-bf16"},
		Namespace: "nvidia",
		Name:      "Nemotron 3.5 Lightning",
		Class:     ClassSmall,

		Output:  65536,
		Context: 262144,

		Efforts: []string{"none", "high"},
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

	// Meta

	{
		ID:        "muse-glimmer-1.5",
		Aliases:   []string{"muse-glimmer-1.5-30b", "muse-glimmer-1.5-30b-nvfp4", "muse-glimmer-1.5-30b-int4"},
		Namespace: "meta",
		Name:      "Muse Glimmer 1.5",
		Class:     ClassSmall,

		// Budget for local inference with a 256K window.
		Output:  65_536,
		Context: 262_144,

		Efforts: []string{"low", "medium", "high", "xhigh"},
	},
}

// Available returns the catalog entries a backend serves, in preference order
// and with each ID resolved to the alias the backend accepts. A nil map means
// availability is unknown and every model is returned.
func Available(available map[string]bool) []Model {
	if available == nil {
		return slices.Clone(Models)
	}

	resolved := make(map[int]string)
	for id, enabled := range available {
		if !enabled {
			continue
		}
		if index := find(id); index >= 0 && preferDeployment(id, resolved[index]) {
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

// Prefer concrete model IDs to tagged variants and rolling OpenRouter aliases.
// Keep the existing lexical tie-break for deployments such as dated snapshots.
func preferDeployment(id, current string) bool {
	if current == "" {
		return true
	}
	if tagged := strings.Contains(id, ":"); tagged != strings.Contains(current, ":") {
		return !tagged
	}
	if rolling := strings.HasPrefix(id, "~"); rolling != strings.HasPrefix(current, "~") {
		return !rolling
	}
	return id > current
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
	// Local servers may advertise Meta's Hugging Face checkpoint IDs.
	if strings.EqualFold(namespace, "meta-models") {
		namespace = "meta"
	}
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
