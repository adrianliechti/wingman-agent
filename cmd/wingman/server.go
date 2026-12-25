package main

import (
	"context"
	"os"
	"strconv"

	"github.com/adrianliechti/go-cli"
	"github.com/adrianliechti/wingman-agent/server"
)

func serverCommand() *cli.Command {
	return &cli.Command{
		Name:     "server",
		Category: "Services",
		Usage:    "Run the web UI server",
		Flags: []cli.Flag{
			cli.Option[portNumber]{Name: "port", Usage: "Listen on local port `N`. If the default is busy, use a free port", DefaultText: strconv.Itoa(server.DefaultPort)},
			cli.BoolFlag{Name: "no-browser", Usage: "Skip opening a browser on startup"},
			cli.StringFlag{Name: "remote", Usage: "Connect through the relay at `URL`", EnvVar: "WINGMAN_REMOTE_URL"},
			cli.StringFlag{Name: "remote-token", Usage: "Register with the relay using `TOKEN`", EnvVar: "WINGMAN_REMOTE_TOKEN"},
		},
		ValidateArgs: cli.ExactArgs(0),
		Action:       runServer,
	}
}

func runServer(ctx context.Context, cmd *cli.Command) error {
	wd, err := os.Getwd()
	if err != nil {
		return err
	}

	srv, err := server.New(ctx, wd, &server.ServerOptions{
		NoBrowser:   cmd.Bool("no-browser"),
		RemoteURL:   cmd.String("remote"),
		RemoteToken: cmd.String("remote-token"),
	})
	if err != nil {
		return err
	}
	defer srv.Close()

	return srv.Run(ctx, cmd.Int("port"))
}
