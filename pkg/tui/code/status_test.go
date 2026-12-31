package code

import (
	"strings"
	"testing"
	"time"

	"github.com/adrianliechti/go-cli/termtext"
)

func TestTurnActivityUsesFooterNotComposer(t *testing.T) {
	a := &App{agent: newUITestAgent(nil), sessionID: "session", editor: NewEditor()}
	a.setPhase(PhaseThinking)

	chrome := a.composerChrome(64)
	if strings.Contains(termtext.Strip(chrome.TopLabel), "Thinking") {
		t.Fatalf("activity leaked into composer chrome: %q", chrome.TopLabel)
	}
	footer := termtext.Strip(a.footerLine(64))
	if !strings.Contains(footer, "Thinking") || !strings.Contains(footer, "esc stop") {
		t.Fatalf("footer missing turn activity: %q", footer)
	}
}

func TestFooterUsageStaysCompact(t *testing.T) {
	a := &App{
		agent: newUITestAgent(nil), sessionID: "session",
		inputTokens: 1200, outputTokens: 345, lastInputTokens: 25, contextWindow: 100,
		usageVisibleUntil: time.Now().Add(time.Minute),
	}
	footer := termtext.Strip(a.footerLine(120))
	for _, want := range []string{"↑", "↓", "75%"} {
		if !strings.Contains(footer, want) {
			t.Errorf("footer missing %q: %q", want, footer)
		}
	}
	for _, unwanted := range []string{"ctx ", " left", "█", "░"} {
		if strings.Contains(footer, unwanted) {
			t.Errorf("footer contains dashboard decoration %q: %q", unwanted, footer)
		}
	}
}

func TestFooterUsageAppearsOnlyWhenFreshOrLow(t *testing.T) {
	a := &App{
		agent: newUITestAgent(nil), sessionID: "session",
		inputTokens: 1200, outputTokens: 345, lastInputTokens: 25, contextWindow: 100,
	}

	quiet := termtext.Strip(a.footerLine(80))
	if strings.Contains(quiet, "↑") || strings.Contains(quiet, "75%") {
		t.Fatalf("stale healthy usage remained visible: %q", quiet)
	}

	a.lastInputTokens = 75
	warning := termtext.Strip(a.footerLine(80))
	if !strings.Contains(warning, "25%") || strings.Contains(warning, "↑") {
		t.Fatalf("low-context footer should show only the warning percentage: %q", warning)
	}

	a.revealUsage(time.Now())
	fresh := termtext.Strip(a.footerLine(80))
	if !strings.Contains(fresh, "↑") || !strings.Contains(fresh, "25%") {
		t.Fatalf("fresh usage summary is incomplete: %q", fresh)
	}

	a.setPhase(PhaseThinking)
	working := termtext.Strip(a.footerLine(80))
	if !strings.Contains(working, "Thinking") || strings.Contains(working, "↑") || strings.Contains(working, "25%") {
		t.Fatalf("active footer mixed stale usage with activity: %q", working)
	}
}

// The branch gives way to the hints on a narrow terminal.
func TestFooterShowsBranchWhenThereIsRoom(t *testing.T) {
	a := &App{agent: newUITestAgent(nil), sessionID: "session", branch: "feature/login"}
	if wide := termtext.Strip(a.footerLine(120)); !strings.HasSuffix(wide, "⎇ feature/login") || !strings.Contains(wide, "transcript") {
		t.Fatalf("wide footer = %q", wide)
	}
	if narrow := termtext.Strip(a.footerLine(70)); strings.Contains(narrow, "feature") || !strings.Contains(narrow, "transcript") {
		t.Fatalf("narrow footer = %q", narrow)
	}
	a.setPhase(PhaseThinking)
	if working := termtext.Strip(a.footerLine(120)); strings.Contains(working, "feature") {
		t.Fatalf("active footer = %q", working)
	}
}
