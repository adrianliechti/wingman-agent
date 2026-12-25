package main

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"os/signal"
	"syscall"

	"github.com/adrianliechti/go-cli"
	"github.com/adrianliechti/wingman-agent/pkg/remote"
)

func relayCommand() *cli.Command {
	return &cli.Command{
		Name:     "relay",
		Category: "Services",
		Usage:    "Run a relay for remote web access",
		Flags: []cli.Flag{
			cli.Option[portNumber]{Name: "port", Value: 8080, Usage: "Listen on HTTP port `N` behind a gateway"},
			cli.StringFlag{Name: "token", Usage: "Authorize workspace registration with `TOKEN`", EnvVar: "WINGMAN_RELAY_TOKEN"},
		},
		ValidateArgs: cli.ExactArgs(0),
		Action:       runRelay,
	}
}

func runRelay(ctx context.Context, cmd *cli.Command) error {
	token := cmd.String("token")
	if token == "" {
		return errors.New("set --token or WINGMAN_RELAY_TOKEN to authorize workspace servers")
	}

	ctx, cancel := signal.NotifyContext(ctx, syscall.SIGTERM)
	defer cancel()
	slog.SetDefault(slog.New(slog.NewTextHandler(cmd.ErrWriter, nil)))
	port := cmd.Int("port")
	fmt.Fprintf(cmd.ErrWriter, "Wingman relay listening on :%d\n", port)
	return remote.NewRelay(token).ListenAndServe(ctx, port)
}
