package main

import (
	"testing"
	"time"

	"github.com/adrianliechti/wingman-agent/pkg/code"
)

func TestTUISessionOptions(t *testing.T) {
	for _, tc := range []struct {
		args []string
		want tuiOptions
	}{
		{nil, tuiOptions{Agent: "wingman"}},
		{[]string{"--agent", "custom-agent", "--continue"}, tuiOptions{Agent: "custom-agent", SessionID: "latest"}},
		{[]string{"--resume", "session-123", "-a", "codex"}, tuiOptions{Agent: "codex", SessionID: "session-123"}},
		{[]string{"--worktree", "topic"}, tuiOptions{Agent: "wingman", Worktree: "topic"}},
		{[]string{"-c", "--fork"}, tuiOptions{Agent: "wingman", SessionID: "latest", Fork: true}},
	} {
		cmd, err := command().Parse(tc.args)
		if err != nil {
			t.Fatal(err)
		}
		if got, err := tuiOptionsFrom(cmd); err != nil || got != tc.want {
			t.Errorf("%q: got %+v, %v, want %+v", tc.args, got, err, tc.want)
		}
	}
}

func TestForkRequiresSession(t *testing.T) {
	cmd, err := command().Parse([]string{"--fork"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := tuiOptionsFrom(cmd); err == nil {
		t.Fatal("accepted --fork without a session to fork")
	}
}

func TestLatestSessionID(t *testing.T) {
	base := time.Date(2026, 8, 1, 12, 0, 0, 0, time.UTC)

	tests := []struct {
		name     string
		sessions []code.SessionInfo
		want     string
	}{
		{
			name: "empty",
		},
		{
			name: "picks most recent regardless of order",
			sessions: []code.SessionInfo{
				{ID: "old", UpdatedAt: base},
				{ID: "newest", UpdatedAt: base.Add(2 * time.Hour)},
				{ID: "newer", UpdatedAt: base.Add(time.Hour)},
			},
			want: "newest",
		},
		{
			name: "falls back to first without timestamps",
			sessions: []code.SessionInfo{
				{ID: "first"},
				{ID: "second"},
			},
			want: "first",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := latestSessionID(tt.sessions); got != tt.want {
				t.Fatalf("latestSessionID() = %q, want %q", got, tt.want)
			}
		})
	}
}
