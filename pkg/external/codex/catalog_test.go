package codex

import (
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"slices"
	"strings"
	"testing"
)

func TestBuildModelCatalogFiltersModelsAndResolvesAliases(t *testing.T) {
	data, err := buildModelCatalog([]string{
		"gpt-6-astra",
		"gpt-6.1-sol",
		"gpt-6-sol",
		"gpt-6-sol",
		"gpt-6-luna",
		"gpt-5.6-terra",
		"gpt-5.4",
		"gpt-5.3-codex",
		"gpt-5.3-codex",
		"gpt-unknown",
		"gpt-5.6",
		"claude-sonnet-5",
	})
	if err != nil {
		t.Fatal(err)
	}

	var catalog struct {
		Models []struct {
			Slug              string `json:"slug"`
			DisplayName       string `json:"display_name"`
			Description       string `json:"description"`
			Visibility        string `json:"visibility"`
			Priority          int    `json:"priority"`
			ContextWindow     int    `json:"context_window"`
			DefaultEffort     string `json:"default_reasoning_level"`
			ShellType         string `json:"shell_type"`
			MultiAgentVersion string `json:"multi_agent_version"`
			ModelMessages     *struct {
				Instructions string `json:"instructions_template"`
			} `json:"model_messages"`
		} `json:"models"`
	}
	if err := json.Unmarshal(data, &catalog); err != nil {
		t.Fatal(err)
	}

	gotIDs := make([]string, 0, len(catalog.Models))
	for i, entry := range catalog.Models {
		gotIDs = append(gotIDs, entry.Slug)
		if entry.Visibility != "list" {
			t.Errorf("model %q visibility = %q, want list", entry.Slug, entry.Visibility)
		}
		if entry.Priority != i+1 {
			t.Errorf("model %q priority = %d, want %d", entry.Slug, entry.Priority, i+1)
		}
		if entry.ModelMessages == nil || entry.ModelMessages.Instructions == "" {
			t.Errorf("model %q has no embedded instructions", entry.Slug)
		}
		if entry.MultiAgentVersion != "v1" {
			t.Errorf("model %q multi-agent version = %q, want v1", entry.Slug, entry.MultiAgentVersion)
		}
	}

	if want := []string{"gpt-6-astra", "gpt-6.1-sol", "gpt-6-sol", "gpt-6-luna", "gpt-5.6-terra", "gpt-5.4", "gpt-5.6"}; !slices.Equal(gotIDs, want) {
		t.Fatalf("model ids = %q, want %q", gotIDs, want)
	}

	astra := catalog.Models[0]
	if astra.DefaultEffort != "low" || astra.ShellType != "shell_command" {
		t.Errorf("Astra catalog metadata = effort %q, shell %q", astra.DefaultEffort, astra.ShellType)
	}
	if !strings.Contains(astra.ModelMessages.Instructions, "You are Codex, an agent based on GPT-6") {
		t.Error("Astra catalog is missing its GPT-6 instructions")
	}
	for _, entry := range catalog.Models[2:4] {
		if entry.DefaultEffort != "medium" || entry.ShellType != "shell_command" || entry.ContextWindow != 272_000 {
			t.Errorf("%s catalog metadata = effort %q, shell %q, context %d", entry.Slug, entry.DefaultEffort, entry.ShellType, entry.ContextWindow)
		}
		if !strings.Contains(entry.ModelMessages.Instructions, "You are Codex, an agent based on GPT-6") {
			t.Errorf("%s is missing GPT-6 instructions", entry.Slug)
		}
	}

	alias := catalog.Models[6]
	if alias.DisplayName != "GPT 5.6 Sol" || alias.ContextWindow != 272_000 {
		t.Errorf("alias metadata = name %q, context %d", alias.DisplayName, alias.ContextWindow)
	}
}

func TestCatalogPreservesUpstreamConfiguration(t *testing.T) {
	var upstream modelCatalog
	if err := json.Unmarshal(embeddedModelCatalog, &upstream); err != nil {
		t.Fatal(err)
	}
	for id, upstreamID := range map[string]string{
		"openai/gpt-6.3-astra":       "gpt-6.3-astra",
		"openai/gpt-6.2-astra":       "gpt-6.2-astra",
		"~openai/GPT-6.2-SOL:latest": "gpt-6.2-sol",
		"gpt-6.1-terra":              "gpt-6.1-terra",
		"gpt-6-astra":                "gpt-6-astra",
		"gpt-6.1-sol":                "gpt-6.1-sol",
		"~openai/GPT-6.1-SOL:latest": "gpt-6.1-sol",
		"gpt-6-sol":                  "gpt-6-sol",
		"gpt-6-luna":                 "gpt-6-luna",
		"gpt-5.6":                    "gpt-5.6-sol",
		"openai/gpt-5.6":             "gpt-5.6-sol",
		"~openai/GPT-6-ASTRA:latest": "gpt-6-astra",
	} {
		t.Run(id, func(t *testing.T) {
			t.Parallel()
			var original map[string]any
			for _, entry := range upstream.Models {
				if entry["slug"] == upstreamID {
					original = entry
				}
			}
			if original == nil {
				t.Fatal("missing dedicated upstream entry")
			}
			data, err := buildModelCatalog([]string{id})
			if err != nil {
				t.Fatal(err)
			}
			var catalog modelCatalog
			if err := json.Unmarshal(data, &catalog); err != nil {
				t.Fatal(err)
			}
			if len(catalog.Models) != 1 || catalog.Models[0]["slug"] != id {
				t.Fatalf("catalog did not preserve backend ID %q: %+v", id, catalog.Models)
			}
			for key, want := range original {
				switch key {
				case "slug", "display_name", "visibility", "priority", "availability_nux", "upgrade", "multi_agent_version":
					continue // Intentional Wingman runtime overrides.
				}
				if got := catalog.Models[0][key]; !reflect.DeepEqual(got, want) {
					t.Errorf("upstream field %q was changed", key)
				}
			}
		})
	}
}

func BenchmarkBuildModelCatalog(b *testing.B) {
	ids := []string{"gpt-6.2-sol", "openai/gpt-6.2-astra"}
	b.ReportAllocs()
	for b.Loop() {
		if _, err := buildModelCatalog(ids); err != nil {
			b.Fatal(err)
		}
	}
}

func TestPrepareModelCatalogCleansUp(t *testing.T) {
	cfg := &CodexConfig{Models: []string{"gpt-5.4"}}
	cleanup, err := PrepareModelCatalog(cfg)
	if err != nil {
		t.Fatal(err)
	}
	path := cfg.ModelCatalog

	if !filepath.IsAbs(path) {
		t.Fatalf("catalog path = %q, want absolute", path)
	}
	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	// Windows has no POSIX permission bits; os.Stat always reports 0666 there.
	if runtime.GOOS != "windows" && info.Mode().Perm()&0o077 != 0 {
		t.Errorf("catalog permissions = %o, want private", info.Mode().Perm())
	}

	cleanup()
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Fatalf("catalog file still exists after cleanup: %v", err)
	}
}

func TestBuildModelCatalogRequiresMatchingModel(t *testing.T) {
	for _, ids := range [][]string{nil, {"claude-sonnet-5"}, {"gpt-5.2", "gpt-unknown"}} {
		_, err := buildModelCatalog(ids)
		if err == nil || !strings.Contains(err.Error(), "no available OpenAI models match") {
			t.Errorf("buildModelCatalog(%q) error = %v, want no matching models", ids, err)
		}
	}
}
