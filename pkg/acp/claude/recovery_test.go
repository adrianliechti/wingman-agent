package claude

import (
	"encoding/json"
	"slices"
	"strings"
	"testing"

	"github.com/adrianliechti/wingman-agent/pkg/acp"
)

func TestRequiresLogin(t *testing.T) {
	for text, want := range map[string]bool{
		"Not logged in · Please run /login":                                             true,
		"Failed to authenticate. API Error: 401 OAuth access token is invalid.":         true,
		"Failed to authenticate: OAuth token revoked. Please log in again to continue.": true,
		"Failed to authenticate. API Error: 403 Request not allowed":                    false,
		"Invalid API key · Fix external API key":                                        false,
		"The server answered API Error: 401, so I would check the token it was sent.":   false,
	} {
		if got := requiresLogin(text); got != want {
			t.Errorf("requiresLogin(%q) = %v", text, got)
		}
	}
}

func TestFenceOutlastsFencesInTheText(t *testing.T) {
	for text, want := range map[string]string{
		"plain":              "```console\nplain\n```",
		"a\n```\nb":          "````console\na\n```\nb\n````",
		"a\n   `````go\nb\n": "``````console\na\n   `````go\nb\n``````",
	} {
		if got := fenced("console", text); got != want {
			t.Errorf("fenced(%q) = %q, want %q", text, got, want)
		}
	}
}

func TestCatalogProcessRunsNoHooks(t *testing.T) {
	given := []string{"--settings", `{"voice":{"enabled":false}}`, "--no-chrome"}
	args := withoutHooks(given)
	var settings map[string]any
	if err := json.Unmarshal([]byte(args[1]), &settings); err != nil || settings["disableAllHooks"] != true || settings["voice"] == nil {
		t.Errorf("settings = %s, %v", args[1], err)
	}
	if strings.Contains(given[1], "disableAllHooks") {
		t.Error("the sessions' own arguments changed")
	}
	if got := withoutHooks(nil); !slices.Equal(got, []string{"--settings", `{"disableAllHooks":true}`}) {
		t.Errorf("without settings = %q", got)
	}
}

func TestTypedClearIsRefused(t *testing.T) {
	a := &Agent{modelsLoaded: true, commands: []acp.AvailableCommand{{Name: "new"}}}
	for text, want := range map[string]string{
		"/clear": "clear", "/reset now": "reset",
		"/new": "", "/clearance": "", " /clear": "", "what does /clear do": "",
	} {
		if got := a.typedClear([]acp.ContentBlock{acp.TextBlock(text)}); got != want {
			t.Errorf("typedClear(%q) = %q, want %q", text, got, want)
		}
	}
}

func TestUnattendedDeniesADangerousRemoval(t *testing.T) {
	const removal = `"decision_reason_type":"safetyCheck","decision_reason":"Dangerous rm operation on critical path"`
	for _, tt := range []struct {
		name, mode, extra string
		denied            bool
	}{
		{"unattended", bypassModeID, removal, true},
		{"another mode", defaultModeID, removal, false},
		{"the user's own rule", bypassModeID, removal + `,"matched_ask_rule":{"rule":"Bash(rm *)"}`, false},
		{"another check", bypassModeID, `"decision_reason_type":"hook","decision_reason":"Dangerous rm operation"`, false},
	} {
		t.Run(tt.name, func(t *testing.T) {
			client := &recordingPermissionClient{pick: optionAllowOnce}
			reply := runPermission(t, client, &approver{currentMode: func() string { return tt.mode }},
				`{"request_id":"r","request":{"subtype":"can_use_tool","tool_name":"Bash","input":{"command":"rm -rf $P/x"},`+tt.extra+`}}`)
			if asked := client.got.Subject != nil; asked == tt.denied || (reply.Behavior == "deny") != tt.denied {
				t.Errorf("asked = %v, reply = %+v", asked, reply)
			}
		})
	}
}
