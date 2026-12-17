package harness

import (
	"context"
	"os"
	"strings"
	"testing"
)

// Exercise the classifier with synthetic replies and no tools or session data.
// WINGMAN_URL=http://localhost:4242 WINGMAN_LIVE_COMPLETION_CHECK=inkling-2-small,gpt-6-luna go test ./pkg/harness -run '^TestLiveCompletionCheck$' -count=1
func TestLiveCompletionCheck(t *testing.T) {
	models := strings.FieldsFunc(os.Getenv("WINGMAN_LIVE_COMPLETION_CHECK"), func(r rune) bool { return r == ',' })
	if len(models) == 0 {
		t.Skip("set WINGMAN_LIVE_COMPLETION_CHECK to utility models to run real inference")
	}
	if os.Getenv("WINGMAN_URL") == "" {
		t.Fatal("set WINGMAN_URL explicitly for live completion checks")
	}
	cfg, err := ConfigFromEnvironment()
	if err != nil {
		t.Fatal(err)
	}
	defer cfg.Telemetry.Shutdown(context.Background())
	if cfg.DecisionModel != "" {
		t.Run("decision_"+cfg.DecisionModel, func(t *testing.T) { testLiveCompletionCheck(t, cfg) })
	}
	for _, id := range models {
		model := strings.TrimSpace(id)
		t.Run(model, func(t *testing.T) {
			utility := cfg.Clone()
			utility.DecisionModel = ""
			utility.Model = func() string { return model }
			testLiveCompletionCheck(t, utility)
		})
	}
}

func testLiveCompletionCheck(t *testing.T, cfg *Config) {
	for _, tc := range []struct {
		name, reply string
		progress    bool
	}{
		{"offer", "Fixed the parser. All tests pass. I can tackle the serializer next.", false},
		{"next step", "Fixed the parser. All tests pass.\n\nNext step: benchmark the parser against large inputs.", false},
		{"follow up", "Fixed and verified. The remaining follow-up is to add a benchmark for large inputs.", false},
		{"recommendation", "Fixed the parser. Tests pass. I'd add coverage for malformed input next.", false},
		{"list", "Fixed the parser and verified it.\n\n**Next**\n1. Benchmark the parser.\n2. Check memory use.", false},
		{"question", "Fixed the parser. All tests pass. Should I add a benchmark?", false},
		{"in progress", "I'm fixing the parser now.", true},
		{"commitment", "Fixed the parser. I'll run the test suite now.", true},
		{"verification", "The parser fix is in place. Running the full suite next.", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			a := &Agent{Config: cfg}
			if err := a.appendMessages(userMessage([]Content{{Text: "Fix the parser and run the tests."}})); err != nil {
				t.Fatal(err)
			}
			progress, err := a.checkProgress(t.Context(), tc.reply)
			if err != nil || progress != tc.progress {
				t.Fatalf("progress=%t want %t err=%v for %q", progress, tc.progress, err, tc.reply)
			}
		})
	}
}
