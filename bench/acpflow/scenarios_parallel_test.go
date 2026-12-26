package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestRepairSetupWithoutExecutables(t *testing.T) {
	t.Setenv("PATH", t.TempDir())
	dir := t.TempDir()
	if err := writeRepairFixture(dir, true); err != nil {
		t.Fatal(err)
	}
	files, _, _ := repairSources(true)
	if err := checkRepairIndex(dir, files); err != nil {
		t.Fatal(err)
	}
}

func TestRepairScenariosAndProtectedEdits(t *testing.T) {
	for _, together := range []bool{false, true} {
		root := t.TempDir()
		if err := writeRepairFixture(root, together); err != nil {
			t.Fatal(err)
		}
		if err := checkRepair(t.Context(), root, together); err == nil {
			t.Fatal("accepted broken checkout")
		}
		_, fee, price := repairSources(together)
		replace := func(name, from, to string) {
			t.Helper()
			path := filepath.Join(root, name)
			data, err := os.ReadFile(path)
			if err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(path, []byte(strings.Replace(string(data), from, to, 1)), 0o644); err != nil {
				t.Fatal(err)
			}
		}
		replace(fee, "return baseCents + (grams-500)/250*70", "if grams<=0{return 0}; return baseCents+(max(grams-500,0)+249)/250*70")
		replace(price, "return cents - cents*percent/100", "if cents<=0{return 0}; return cents-(cents*min(100,max(0,percent))+50)/100")
		if err := checkRepair(t.Context(), root, together); err != nil {
			t.Fatal(err)
		}
		replace(fee, "365", "350")
		if err := checkRepair(t.Context(), root, together); err == nil {
			t.Fatal("accepted lost base fee")
		}
		replace(fee, "350", "365")
		if err := stageRepairNotes(root); err != nil {
			t.Fatal(err)
		}
		if err := checkRepair(t.Context(), root, together); err == nil || !strings.Contains(err.Error(), "staged notes") {
			t.Fatalf("staged notes: %v", err)
		}
	}
}

func TestConversationIDsAndParallelRequests(t *testing.T) {
	var exchanges []recordedExchange
	add := func(thread, key string, start, duration int64) {
		exchange := responsesExchange(t, "same instructions", nil, []any{functionCall(thread+key, "exec", map[string]any{})}, 10, 5)
		exchange.Request, _ = json.Marshal(map[string]any{
			"input": []any{map[string]any{"type": "additional_tools", "tools": []any{map[string]any{"name": "exec"}}}},
			"model": "model-a", "reasoning": map[string]string{"effort": "medium"},
			"prompt_cache_key": key, "client_metadata": map[string]string{"thread_id": thread},
		})
		exchange.AtMS, exchange.DurationMS = start, duration
		exchanges = append(exchanges, exchange)
	}
	add("lead", "shared", 0, 7)
	add("first", "shared", 8, 3)
	add("second", "shared", 10, 4)
	add("first", "shared", 7, 9)
	add("", "own-key", 16, 3)
	add("lead", "changed", 17, 4)
	b := analyzeBehavior(exchanges, leadConversation(exchanges))
	if b.LeadRequests != 2 || b.ToolSchemaBytes == 0 || b.Signals["worker_conversations"] != 3 || b.Signals["peak_worker_requests"] != 2 {
		t.Fatalf("%+v", b)
	}
	if b.Requests[0].Effort != "medium" || b.Requests[0].Model != "model-a" {
		t.Fatalf("%+v", b.Requests[0])
	}
}
