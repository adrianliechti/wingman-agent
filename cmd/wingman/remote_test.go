package main

import (
	"bytes"
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/adrianliechti/wingman-agent/pkg/code"
	"github.com/adrianliechti/wingman-agent/pkg/code/remote"
	"github.com/adrianliechti/wingman-agent/pkg/device"
	codetui "github.com/adrianliechti/wingman-agent/pkg/tui/code"
	"github.com/adrianliechti/wingman-agent/server"
)

func TestParseRemoteName(t *testing.T) {
	for name, want := range map[string]remoteName{
		"claude@home":              {"claude", "home", ""},
		"@home":                    {"", "home", ""},
		"claude@home:~/Projects/x": {"claude", "home", "~/Projects/x"},
		`codex@pc:C:\work`:         {"codex", "pc", `C:\work`},
	} {
		if got, ok := parseRemoteName(name); !ok || got != want {
			t.Errorf("%s: %+v %v", name, got, ok)
		}
	}
	for _, name := range []string{"claude", "claude@", "claude@:~/x"} {
		if _, ok := parseRemoteName(name); ok {
			t.Errorf("%s names another computer", name)
		}
	}
}

// remoteTestHome lets this computer use an agent on another one called home.
func remoteTestHome(t *testing.T) (folder string) {
	t.Helper()
	model := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/v1/models" {
			w.Header().Set("Content-Type", "application/json")
			fmt.Fprint(w, `{"object":"list","data":[{"id":"gpt-6-sol"}]}`)
			return
		}
		w.Header().Set("Content-Type", "text/event-stream")
		fmt.Fprint(w, `data: {"type":"response.output_text.delta","sequence_number":1,"item_id":"answer","output_index":0,"content_index":0,"delta":"Hello from home"}`+"\n\n")
		fmt.Fprint(w, `data: {"type":"response.completed","sequence_number":2,"response":{"output":[{"type":"message","id":"answer","role":"assistant","status":"completed","phase":"final_answer","content":[{"type":"output_text","text":"Hello from home","annotations":[]}]}],"usage":{"input_tokens":4,"output_tokens":2}}}`+"\n\ndata: [DONE]\n\n")
	}))
	t.Cleanup(model.Close)
	t.Setenv("WINGMAN_URL", model.URL)
	t.Setenv("WINGMAN_MODEL", "gpt-6-sol")
	user, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("HOME", user)
	t.Setenv("USERPROFILE", user)
	t.Setenv("PATH", t.TempDir()) // no other agents
	folder = filepath.Join(user, "Projects", "x")
	if err := os.MkdirAll(folder, 0o755); err != nil {
		t.Fatal(err)
	}

	url, password := relayTestServer(t)
	t.Setenv("WINGMAN_HOME", t.TempDir())
	if _, err := runRelay(t, password, "join", url, "--name", "home"); err != nil {
		t.Fatal(err)
	}
	home, err := device.Open()
	if err != nil {
		t.Fatal(err)
	}
	host, err := server.NewHost(t.Context(), &server.HostOptions{Token: "token"})
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	online, served := make(chan struct{}, 1), make(chan struct{})
	go func() {
		defer close(served)
		_ = home.Serve(ctx, host.DeviceHandler(), func(err error) {
			if err == nil {
				online <- struct{}{}
			}
		})
	}()
	t.Cleanup(func() { cancel(); <-served; host.Close() })
	select {
	case <-online:
	case <-time.After(10 * time.Second):
		t.Fatal("the computer did not reach the relay")
	}
	t.Setenv("WINGMAN_HOME", t.TempDir())
	if _, err := runRelay(t, password, "join", url, "--name", "office", "--client"); err != nil {
		t.Fatal(err)
	}
	return folder
}

func TestAgentOfAnotherComputer(t *testing.T) {
	folder := remoteTestHome(t)
	run := func(args ...string) (string, error) {
		app := command()
		var out, errOut bytes.Buffer
		app.Writer, app.ErrWriter, app.Reader = &out, &errOut, strings.NewReader("")
		err := app.RunArgs(t.Context(), append([]string{"exec"}, args...))
		return strings.TrimSpace(out.String()), err
	}
	if out, err := run("--agent", "wingman@home:~/Projects/x", "hello"); err != nil || out != "Hello from home" {
		t.Fatalf("%q %v", out, err)
	}
	if out, err := run("resume", "--agent", "wingman@home:~/Projects/x", "--last", "again"); err != nil || out != "Hello from home" {
		t.Fatalf("%q %v", out, err)
	}
	missing := "no such file"
	if runtime.GOOS == "windows" {
		missing = "cannot find the file"
	}
	for want, args := range map[string][]string{
		"no device":         {"--agent", "wingman@nowhere", "hello"},
		`no agent "claude"`: {"--agent", "claude@home", "hello"},
		"this device":       {"--agent", "wingman@office", "hello"},
		missing:             {"--agent", "wingman@home:~/missing", "hello"},
		"for this device; ": {"--agent", "wingman@home", "--cd", folder, "hello"},
	} {
		if _, err := run(args...); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%q: %v", args, err)
		}
	}

	choices, err := listAgents(t.Context())
	want := []codetui.AgentChoice{{ID: "wingman", Name: "Wingman"}, {ID: "wingman@home", Name: "Wingman", Computer: "home"}}
	if err != nil || !slices.Equal(choices, want) {
		t.Fatalf("%+v %v", choices, err)
	}

	open := func(wd string, opts tuiOptions) (*agentSession, string) {
		session, err := openAgentSession(t.Context(), wd, opts)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = session.host.Close() })
		_, where := session.host.agent.(*remote.Agent).Location()
		return session, where
	}
	// The same place in the home directory there, else a new folder.
	same, where := open(folder, tuiOptions{Agent: "wingman@home"})
	if where != filepath.ToSlash(folder) {
		t.Fatalf("it works in %s", where)
	}
	sessions, err := same.host.agent.ListSessions(t.Context())
	if err != nil || len(sessions) != 1 || len(same.host.agent.Messages(sessions[0].ID)) != 0 {
		t.Fatalf("sessions %+v %v", sessions, err)
	}
	if _, where := open(t.TempDir(), tuiOptions{Agent: "wingman@home"}); where == "" || where == folder {
		t.Fatalf("it works in %q", where)
	}
	again, where := open(t.TempDir(), tuiOptions{Agent: "wingman@home", SessionID: sessions[0].ID})
	if where != folder || len(again.host.agent.Messages(again.sessionID)) != 4 {
		t.Fatalf("the session is in %s with %d messages", where, len(again.host.agent.Messages(again.sessionID)))
	}
	if _, err := openAgentSession(t.Context(), folder, tuiOptions{Agent: "wingman@home", SessionID: sessions[0].ID, Fork: true}); err == nil {
		t.Fatal("forked a session of another computer")
	}
	if _, err := openAgentSession(t.Context(), folder, tuiOptions{Agent: "wingman@home", SessionID: "missing"}); err == nil || !strings.Contains(err.Error(), code.ErrSessionNotFound.Error()) {
		t.Fatalf("a missing session: %v", err)
	}
}
