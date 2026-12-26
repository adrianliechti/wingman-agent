package prompt

import (
	"testing"

	"github.com/adrianliechti/wingman-agent/pkg/model"
)

// catalogRouting records the models/ directory each Claude and GPT catalog
// model must use. Routing is by longest prefix, so a new minor version would
// otherwise inherit an older sibling's prompt or the family default without
// any failure. Add new catalog models here with a deliberate choice.
var catalogRouting = map[string]string{
	"claude-sonnet-5-6": "claude-lean",
	"claude-sonnet-5-5": "claude-lean",
	"claude-haiku-5-5":  "claude-haiku-5-5",
	"claude-opus-5-5":   "claude-lean",
	"claude-fable-5-2":  "claude-fable-5-2",

	"gpt-6.3-astra": "gpt-6-3-astra",
	"gpt-6.2-astra": "gpt-6-2",
	"gpt-6.2-sol":   "gpt-6-2",
	"gpt-6-astra":   "gpt-6-astra",
	"gpt-6.1-sol":   "gpt-6-1-sol",
	"gpt-6.1-terra": "gpt-6-astra",
	"gpt-6-sol":     "gpt-6-sol",
	"gpt-6-luna":    "gpt-6-luna",
	"gpt-5.6-sol":   "gpt",
	"gpt-5.6-terra": "gpt",
	"gpt-5.6-luna":  "gpt",
}

func TestCatalogModelRouting(t *testing.T) {
	listed := map[string]bool{}

	for _, selected := range model.Models {
		got := variantKey(selected.ID)

		if selected.Namespace != "anthropic" && selected.Namespace != "openai" {
			if got != "" {
				t.Errorf("%s/%s uses models/%s, want the shared fallback", selected.Namespace, selected.ID, got)
			}
			continue
		}

		want, ok := catalogRouting[selected.ID]
		if !ok {
			t.Errorf("%s has no routing decision (it currently uses %q); add it to catalogRouting", selected.ID, got)
			continue
		}
		listed[selected.ID] = true

		if _, ok := variants[want]; !ok {
			t.Errorf("%s is routed to models/%s, which does not exist", selected.ID, want)
			continue
		}
		if got != want {
			t.Errorf("%s uses models/%s, want models/%s", selected.ID, got, want)
		}
		for _, alias := range append([]string{selected.Namespace + "/" + selected.ID, selected.ID + ":latest"}, selected.Aliases...) {
			if aliased := variantKey(alias); aliased != want {
				t.Errorf("%s (alias of %s) uses models/%s, want models/%s", alias, selected.ID, aliased, want)
			}
		}
	}

	for id := range catalogRouting {
		if !listed[id] {
			t.Errorf("catalogRouting lists %s, which is not a Claude or GPT catalog model", id)
		}
	}
}
