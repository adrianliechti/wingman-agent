package main

import (
	"context"
	"fmt"
	"os"
	"os/signal"

	"github.com/adrianliechti/go-cli"
	"github.com/adrianliechti/wingman-agent/pkg/code"
)

func main() {
	ctx, cancel := signal.NotifyContext(context.Background(), shutdownSignals()...)
	defer cancel()

	app := command()
	app.Before = func(ctx context.Context, _ *cli.Command) (context.Context, error) {
		go code.RemoveLegacyTools()
		return ctx, nil
	}
	if err := app.Run(ctx, os.Args); err != nil {
		fmt.Fprintln(os.Stderr, "Error:", withoutControls(err.Error()))
		os.Exit(1)
	}
}

func command() cli.Command {
	return cli.Command{
		Name:                  "wingman",
		Usage:                 "Wingman — AI coding agent",
		Description:           "Run wingman without a command to open the terminal UI.",
		EnableShellCompletion: true,
		Suggest:               true,
		Flags: []cli.Flag{
			cli.StringFlag{Name: "agent", Aliases: []string{"a"}, Value: code.BuiltinAgentName, ActionOnly: true, Usage: agentUsage},
			cli.BoolFlag{Name: "continue", Aliases: []string{"c"}, ActionOnly: true, Usage: "Resume the agent's latest session"},
			cli.StringFlag{Name: "resume", Aliases: []string{"r"}, ActionOnly: true, Usage: "Resume the session with this `ID`"},
			cli.BoolFlag{Name: "fork", ActionOnly: true, Usage: "Continue in a copy of the resumed session"},
			cli.StringFlag{Name: "worktree", Aliases: []string{"w"}, ActionOnly: true, Usage: worktreeUsage},
		},
		Commands: []*cli.Command{
			execCommand(),
			runCommand(),
			acpCommand(),
			mcpCommand(),
			extractCommand(),
			serverCommand(),
			hostCommand(),
			relayCommand(),
			worktreeCommand(),
		},
		ValidateArgs: func(args cli.Args) error {
			if args.Present() {
				return fmt.Errorf("unknown command %q (run 'wingman --help' for usage)", args.First())
			}
			return nil
		},
		Action: func(ctx context.Context, cmd *cli.Command) error {
			opts, err := tuiOptionsFrom(cmd)
			if err != nil {
				return err
			}
			return runTUI(ctx, opts)
		},
	}
}

const agentUsage = "Select an agent by `NAME`, or by NAME@COMPUTER[:FOLDER] on another computer"
