package main

import (
	"context"
	"strconv"

	"github.com/adrianliechti/go-cli"
	"github.com/adrianliechti/wingman-agent/server"
)

func hostCommand() *cli.Command {
	return &cli.Command{
		Name:     "host",
		Category: "Services",
		Usage:    "Run an Agent Host Protocol server for local projects",
		Flags: []cli.Flag{
			cli.Option[portNumber]{Name: "port", Usage: "Listen on local port `N`. If the default is busy, use a free port", DefaultText: strconv.Itoa(server.DefaultHostPort)},
			cli.StringFlag{Name: "token", Usage: "Require clients to supply `TOKEN`", EnvVar: "WINGMAN_HOST_TOKEN"},
		},
		ValidateArgs: cli.ExactArgs(0),
		Action:       runHost,
	}
}

func runHost(ctx context.Context, cmd *cli.Command) error {
	host, err := server.NewHost(ctx, &server.HostOptions{Token: cmd.String("token")})
	if err != nil {
		return err
	}
	defer host.Close()

	return host.Run(ctx, cmd.Int("port"))
}
