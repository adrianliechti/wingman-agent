package server

import (
	"encoding/json"
	"testing"
	"time"

	"github.com/adrianliechti/wingman-agent/internal/testenv"
)

// A checkout by another program that changes no file still refreshes the
// Git status of connected windows.
func TestForeignCheckoutRefreshesGitStatus(t *testing.T) {
	testenv.UserHome(t)
	testenv.WingmanHome(t)
	dir := testenv.GitRepo(t)
	testenv.Git(t, dir, "commit", "-q", "--allow-empty", "-m", "first")
	s, err := New(t.Context(), dir, &ServerOptions{NoBrowser: true})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(s.Close)
	observer := reviewSessionsObserver(t, s.Project, "1.1.0", "ahp-root://")
	testenv.Git(t, dir, "checkout", "-q", "-b", "elsewhere")

	deadline := time.After(10 * time.Second)
	for {
		select {
		case data := <-observer.writer.outbox:
			var frame struct {
				Method string `json:"method"`
				Params struct {
					Event Frame `json:"event"`
				} `json:"params"`
			}
			if err := json.Unmarshal(data, &frame); err != nil {
				t.Fatal(err)
			}
			if frame.Method == "x-wingman/workspaceChanged" && frame.Params.Event.Type == EvtDiffsChanged {
				return
			}
		case <-deadline:
			t.Fatal("the checkout was not announced")
		}
	}
}
