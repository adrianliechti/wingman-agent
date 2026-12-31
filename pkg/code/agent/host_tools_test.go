package agent

import (
	"slices"
	"strings"
	"testing"

	"github.com/adrianliechti/wingman-agent/pkg/harness/tool"
	"github.com/adrianliechti/wingman-agent/pkg/harness/tool/browser"
)

func TestHostToolsJoinTheSessionNotItsSubagents(t *testing.T) {
	a := New(newOptionsTestWorkspace(t), Config{Options: Options{DisableSandbox: noSandbox}}, nil)
	defer a.Close()
	id, err := a.NewSession(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if err := a.SetHostTools("missing", func() []tool.Tool { return nil }); err == nil {
		t.Fatal("an unknown session took tools")
	}
	lent := []tool.Tool{{Name: "read", Description: "the host's reader"}, {Name: "host_only", Description: "only the host has it"}}
	if err := a.SetHostTools(id, func() []tool.Tool { return lent }); err != nil {
		t.Fatal(err)
	}
	s := a.session(id)
	described := func(tools []tool.Tool, name string) (found []string) {
		for _, t := range tools {
			if t.Name == name {
				found = append(found, t.Description)
			}
		}
		return found
	}
	own := s.catalogTools()
	if reads := described(own, "read"); len(reads) != 1 || reads[0] == "the host's reader" || len(described(own, "host_only")) != 0 {
		t.Fatalf("the host's tools reached the catalogue that subagents share: %q", reads)
	}
	tools := s.sessionTools()
	if reads := described(tools, "read"); !slices.Equal(reads, []string{"the host's reader"}) {
		t.Fatalf("read tools of the session: %q", reads)
	}
	if len(described(tools, "host_only")) != 1 || len(tools) != len(own)+1 {
		t.Fatalf("session has %d tools, its catalogue %d", len(tools), len(own))
	}
}

func TestBrowserToolRespectsAutomationSetting(t *testing.T) {
	a := New(newOptionsTestWorkspace(t), Config{Options: Options{DisableBrowserAutomation: true}}, nil)
	defer a.Close()
	if _, ok := a.BrowserTool(nil); ok {
		t.Fatal("disabled browser automation exposed browser control")
	}
}

func TestBrowserViewLetsTheAgentOnlyRead(t *testing.T) {
	workspace := newOptionsTestWorkspace(t)
	t.Setenv("WINGMAN_BROWSER", "view")
	a := New(workspace, Config{Options: optionsFromEnvironment()}, nil)
	defer a.Close()
	tab := browser.New(t.Context())
	defer tab.Close()
	control, ok := a.BrowserTool(tab)
	if !ok {
		t.Fatal("view removed the browser tool")
	}
	if _, err := control.Execute(t.Context(), map[string]any{"action": "navigate", "url": "https://example.com"}); err == nil || !strings.Contains(err.Error(), "turned off") {
		t.Fatalf("navigate: %v", err)
	}
}

func TestComputerUseRequiresExplicitApprovalEvenWhenUnattended(t *testing.T) {
	t.Setenv("WINGMAN_COMPUTER", "")
	t.Setenv("WINGMAN_COMPUTER_USE", "function")
	state := &sessionState{}
	state.unattended.Store(true)
	a := &Agent{cfg: Config{Options: optionsFromEnvironment()}, sessions: map[string]*sessionState{"owner": state}}
	opts, enabled := a.ComputerUse()
	if !enabled || !opts.Function || opts.ViewOnly {
		t.Fatalf("computer options: %+v, enabled %t", opts, enabled)
	}
	if opts.Approve != nil {
		t.Fatal("unattended agent supplied its own computer approval")
	}
	t.Setenv("WINGMAN_COMPUTER", "view")
	a.cfg.Options = optionsFromEnvironment()
	if opts, enabled := a.ComputerUse(); !enabled || !opts.ViewOnly {
		t.Fatalf("view: computer options %+v, enabled %t", opts, enabled)
	}
	t.Setenv("WINGMAN_COMPUTER", "off")
	a.cfg.Options = optionsFromEnvironment()
	if _, enabled := a.ComputerUse(); enabled {
		t.Fatal("disabled computer use was offered")
	}
}
