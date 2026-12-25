package main

import (
	"context"
	"errors"
	"slices"
	"strings"
	"testing"

	"github.com/adrianliechti/go-cli"
	"github.com/adrianliechti/wingman-agent/pkg/external"
)

func TestServiceOptions(t *testing.T) {
	t.Setenv("WINGMAN_REMOTE_TOKEN", "remote")
	t.Setenv("WINGMAN_HOST_TOKEN", "host")
	t.Setenv("WINGMAN_RELAY_TOKEN", "relay")
	for _, tc := range []struct {
		args             string
		port             int
		tokenFlag, token string
	}{
		{"server", 0, "remote-token", "remote"},
		{"host --port 09090", 9090, "token", "host"}, // decimal even with a leading zero
		{"relay", 8080, "token", "relay"},
	} {
		cmd, err := command().Parse(strings.Fields(tc.args))
		if err != nil || cmd.Int("port") != tc.port || cmd.String(tc.tokenFlag) != tc.token {
			t.Errorf("%s: unexpected service options, err=%v", tc.args, err)
		}
	}
}

func TestAgentFlagScope(t *testing.T) {
	for _, args := range []string{
		"server --continue",
		"--agent codex exec prompt",
		"acp --listen address codex",
		"acp pi --model invalid",
		"acp codex --listen address",
	} {
		if _, err := command().Parse(strings.Fields(args)); err == nil {
			t.Errorf("accepted %q", args)
		}
	}
}

func TestRunPassesArgumentsThrough(t *testing.T) {
	want := []string{"--help", "-it", "--", "", "two words", "completion", "--query"}
	failure := errors.New("agent exited")
	app := command()
	run := app.Command("run")
	run.Commands = []*cli.Command{runTarget("fake", func(ctx context.Context, args []string, opts *external.Options) error {
		if ctx != t.Context() || !slices.Equal(args, want) || opts != nil {
			t.Errorf("got %q and options %v", args, opts)
		}
		return failure
	})}
	if err := app.RunArgs(t.Context(), append([]string{"run", "fake"}, want...)); !errors.Is(err, failure) {
		t.Fatalf("lost launcher error: %v", err)
	}
	for _, args := range [][]string{{"run"}, {"run", "missing"}} {
		if err := app.RunArgs(t.Context(), args); err == nil {
			t.Errorf("accepted %q", args)
		}
	}
}
