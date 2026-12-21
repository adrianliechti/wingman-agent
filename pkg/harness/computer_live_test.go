package harness

import (
	"context"
	"fmt"
	"math/rand/v2"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/adrianliechti/wingman-agent/pkg/harness/tool"
	"github.com/adrianliechti/wingman-agent/pkg/harness/tool/browser"
	"github.com/adrianliechti/wingman-agent/pkg/harness/tool/computer"
)

// Opt in with WINGMAN_LIVE_COMPUTER_USE=<model> and WINGMAN_URL. The model
// gets only a disposable Scout page. No OS input, files or other tools.
func TestLiveComputerUse(t *testing.T) {
	model := os.Getenv("WINGMAN_LIVE_COMPUTER_USE")
	if model == "" {
		t.Skip("set WINGMAN_LIVE_COMPUTER_USE to run real inference")
	}
	if os.Getenv("WINGMAN_URL") == "" {
		t.Fatal("explicit WINGMAN_URL required")
	}
	ctx, cancel := context.WithTimeout(t.Context(), 2*time.Minute)
	defer cancel()
	value := fmt.Sprint(1000 + rand.IntN(9000))
	receipt := fmt.Sprint(100000 + rand.IntN(900000))
	page := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/html")
		fmt.Fprintf(w, `<!doctype html><title>Inventory</title>
		<style>body{margin:80px;font:26px sans-serif}input,button{padding:14px;font:24px sans-serif}button{background:#165dc9;color:white}</style>
		<h1>Inventory check</h1><p>Item count: %s</p>
		<input id="count" placeholder="Enter item count">
		<button onclick="document.getElementById('result').textContent=document.getElementById('count').value==='%s'?'Saved. Receipt %s':'Check the item count'">Save</button>
		<p id="result"></p>`, value, value, receipt)
	}))
	defer page.Close()
	surface, err := browser.ComputerPage(ctx, page.URL)
	if err != nil {
		t.Fatal(err)
	}
	shared := computer.New(ctx, surface, func(update computer.Update) {
		if update.Status == "done" || update.Status == "failed" {
			t.Logf("%s %v %s", update.Status, update.Actions, update.Error)
		}
	})
	defer shared.Close()
	control := shared.Tool(computer.Options{Function: os.Getenv("WINGMAN_COMPUTER_USE") == "function", Approve: func(context.Context, computer.Update) (bool, error) { return true, nil }})
	cfg, err := ConfigFromEnvironment()
	if err != nil {
		t.Fatal(err)
	}
	defer cfg.Telemetry.Shutdown(context.Background())
	cfg.Model = func() string { return model }
	cfg.Effort = func() string { return "low" }
	cfg.MaxTurns = 8
	cfg.Tools = func() []tool.Tool { return []tool.Tool{control} }
	a := &Agent{Config: cfg}
	t.Logf("model %s, native computer %t", model, control.NativeComputer)
	if err := runLoopTurn(ctx, a, "Use Computer Use to read the item count in the simulated inventory page. Type it into the field and click Save. Reply with just the receipt number shown after saving."); err != nil {
		t.Fatal(err)
	}
	reply := lastAssistantText(a.MessagesSnapshot())
	if !strings.Contains(reply, receipt) {
		t.Fatalf("reply %q, want receipt %s", reply, receipt)
	}
	t.Logf("confirmed receipt %s", receipt)
}
