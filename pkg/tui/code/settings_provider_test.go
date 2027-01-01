package code

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/adrianliechti/go-cli/termtext"
	"github.com/adrianliechti/go-cli/tui"
	"github.com/adrianliechti/wingman-agent/internal/testenv"
	"github.com/adrianliechti/wingman-agent/pkg/code"
	"github.com/adrianliechti/wingman-agent/pkg/settings"
)

func TestProviderSettings(t *testing.T) {
	a := newSettingsPagesTestApp(t)
	a.quit = make(chan struct{})
	for _, name := range []string{"WINGMAN_URL", "OPENAI_API_KEY", "OPENROUTER_API_KEY", "OLLAMA_HOST", "OLLAMA_API_KEY"} {
		t.Setenv(name, "")
	}
	gateway := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/models" || r.Header.Get("Authorization") != "Bearer sk-right" {
			http.Error(w, "wrong key", http.StatusUnauthorized)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"object":"list","data":[{"id":"gpt-6-sol"}]}`))
	}))
	defer gateway.Close()
	restarts := 0
	a.WithAgents(AgentSource{Restart: func(string) { restarts++ }})
	stored := func() *settings.Provider {
		t.Helper()
		value, err := settings.LoadProvider()
		if err != nil {
			t.Fatal(err)
		}
		return value
	}
	enter := func(key string) {
		t.Helper()
		a.popup = nil
		a.runSettingsCommand("provider")
		pick(t, a, "Wingman")
		answer(t, a, "Address", gateway.URL+"/")
		pick(t, a, "Yes")
		until(t, a, "the key question", func() bool { return a.askActive && a.editor.secret })
		answer(t, a, "API key", key)
	}

	if providerInUse() != "" {
		t.Fatalf("uses %s", providerInUse())
	}
	enter("sk-wrong")
	until(t, a, "the problem", func() bool {
		return a.popup != nil && strings.Contains(termtext.Strip(strings.Join(a.popup.header, "\n")), "cannot use")
	})
	pick(t, a, "Cancel")
	until(t, a, "the page", func() bool { return a.popup != nil && a.popup.title == "settings › provider" })
	if stored() != nil || restarts != 0 {
		t.Fatal("saved a provider that was declined")
	}

	enter("sk-right")
	pick(t, a, "Use it")
	until(t, a, "the restart", func() bool { return restarts == 1 })
	if value := stored(); value == nil || *value != (settings.Provider{Type: "wingman", URL: gateway.URL + "/v1", Token: "sk-right"}) {
		t.Fatalf("stored %+v", value)
	}
	if strings.Contains(screen(a), "sk-") {
		t.Error("the key is in the chat")
	}
	if info, err := os.Stat(filepath.Join(os.Getenv("WINGMAN_HOME"), "provider.json")); err != nil || runtime.GOOS != "windows" && info.Mode().Perm() != 0o600 {
		t.Errorf("%v, %v", info, err)
	}

	// The environment wins, so there is nothing to restart for.
	a, _ = newSettingsTestApp(t)
	a.WithAgents(AgentSource{Restart: func(string) { restarts++ }})
	t.Setenv("OPENAI_API_KEY", "sk-env")
	a.runSettingsCommand("provider")
	if text := termtext.Strip(strings.Join(a.popup.header, "\n")); !strings.Contains(text, "OPENAI_API_KEY is set") {
		t.Errorf("header %q", text)
	}
	if item, _ := a.popup.Current(); item.ID != "wingman" || !item.Checked {
		t.Errorf("at %+v", item)
	}
	pick(t, a, "Forget the provider")
	pick(t, a, "Forget it")
	// The page opens once the file is gone. Looking for the file before that
	// fails on Windows, which neither reads nor deletes a file in use.
	until(t, a, "the page again", func() bool { return a.popup != nil && a.popup.title == "settings › provider" })
	if stored() != nil {
		t.Errorf("still stored, chat %q", a.chat)
	}
	if restarts != 1 {
		t.Error("restarted although the environment decides")
	}
}

type failingModelAgent struct{ *uiTestAgent }

func (failingModelAgent) FetchModels(context.Context) error { return errors.New("connection refused") }

func TestStartupPointsToTheProviderSettings(t *testing.T) {
	testenv.WingmanHome(t)
	for _, name := range []string{"WINGMAN_URL", "OPENAI_API_KEY", "OPENROUTER_API_KEY", "OLLAMA_HOST", "OLLAMA_API_KEY"} {
		t.Setenv(name, "")
	}
	for _, chosen := range []bool{false, true} {
		if chosen {
			t.Setenv("OPENAI_API_KEY", "sk-env")
		}
		agent := failingModelAgent{newUITestAgent(nil)}
		agent.workspace = &code.Workspace{RootPath: t.TempDir()}
		app := New(t.Context(), agent, "session")
		app.WithTerminal(tui.NewVirtualTerminal(strings.NewReader(""), io.Discard, 100, 24))
		done := make(chan error, 1)
		go func() { done <- app.Run() }()
		text := make(chan string)
		deadline := time.Now().Add(5 * time.Second)
		shown := ""
		for !strings.Contains(shown, "connection refused") && time.Now().Before(deadline) {
			app.post(func() { chat := termtext.Strip(strings.Join(app.chat, "\n")); go func() { text <- chat }() })
			shown = <-text
		}
		app.stop()
		if err := <-done; err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(shown, "connection refused") || strings.Contains(shown, "/settings provider") == chosen {
			t.Errorf("provider chosen %t: %s", chosen, shown)
		}
	}
}
