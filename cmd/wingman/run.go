package main

import (
	"context"
	"fmt"

	"github.com/adrianliechti/go-cli"
	"github.com/adrianliechti/wingman-agent/pkg/external"
	"github.com/adrianliechti/wingman-agent/pkg/external/antigravity"
	"github.com/adrianliechti/wingman-agent/pkg/external/claude"
	"github.com/adrianliechti/wingman-agent/pkg/external/claude-desktop"
	"github.com/adrianliechti/wingman-agent/pkg/external/codex"
	"github.com/adrianliechti/wingman-agent/pkg/external/copilot"
	"github.com/adrianliechti/wingman-agent/pkg/external/gemini"
	"github.com/adrianliechti/wingman-agent/pkg/external/goose"
	"github.com/adrianliechti/wingman-agent/pkg/external/junie"
	"github.com/adrianliechti/wingman-agent/pkg/external/opencode"
	"github.com/adrianliechti/wingman-agent/pkg/external/pi"
)

func runCommand() *cli.Command {
	return &cli.Command{
		Name:        "run",
		Usage:       "Run an external agent through Wingman",
		Description: "All arguments after the agent name go directly to its CLI, including --help.",
		ArgsUsage:   "AGENT [ARG...]",
		Commands: []*cli.Command{
			runTarget("antigravity", antigravity.Run),
			runTarget("claude", claude.Run),
			runTarget("claude-desktop", claudedesktop.Run),
			runTarget("codex", codex.Run),
			runTarget("copilot", copilot.Run),
			runTarget("gemini", gemini.Run),
			runTarget("goose", goose.Run),
			runTarget("junie", junie.Run),
			runTarget("opencode", opencode.Run),
			runTarget("pi", pi.Run),
		},
		Action: func(_ context.Context, cmd *cli.Command) error {
			if cmd.NArg() == 0 {
				return fmt.Errorf("missing run target (run 'wingman run --help' for usage)")
			}
			return fmt.Errorf("unknown run target %q (run 'wingman run --help' for usage)", cmd.Args().First())
		},
	}
}

func runTarget(name string, run func(context.Context, []string, *external.Options) error) *cli.Command {
	return &cli.Command{
		Name:            name,
		ArgsUsage:       "[ARG...]",
		SkipFlagParsing: true,
		HideHelp:        true,
		Action: func(ctx context.Context, cmd *cli.Command) error {
			return run(ctx, cmd.Args(), nil)
		},
	}
}
