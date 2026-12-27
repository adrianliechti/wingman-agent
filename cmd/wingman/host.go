package main

import (
	"context"
	"fmt"
	"os"
	"strconv"
	"sync"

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
			cli.BoolFlag{Name: "remote", Usage: "Let your other devices control this one (see 'wingman devices'); implied by " + deviceKeyEnv},
		},
		ValidateArgs: cli.ExactArgs(0),
		Action:       runHost,
	}
}

func runHost(ctx context.Context, cmd *cli.Command) error {
	d, worker, err := remoteDevice(cmd.Bool("remote"))
	if err != nil {
		return err
	}
	host, err := server.NewHost(ctx, &server.HostOptions{Token: cmd.String("token")})
	if err != nil {
		return err
	}
	defer host.Close()
	if d == nil {
		return host.Run(ctx, cmd.Int("port"))
	}

	ctx, cancel := context.WithCancelCause(ctx)
	defer cancel(nil)
	var remote sync.WaitGroup
	remote.Go(func() {
		err := d.Serve(ctx, host.DeviceHandler(), func(err error) {
			if err != nil {
				fmt.Fprintf(os.Stderr, "Remote control interrupted: %v\n", err)
				return
			}
			fmt.Fprintf(os.Stderr, "Your devices can control this one as %s (%s)\n", d.Name, d.ID.Short())
		})
		if err == nil {
			return
		}
		fmt.Fprintf(os.Stderr, "Remote control stopped: %v\n", err)
		if worker {
			cancel(err)
		}
	})
	err = host.Run(ctx, cmd.Int("port"))
	if cause := context.Cause(ctx); worker && cause != nil && cause != context.Canceled {
		err = cause
	}
	cancel(nil)
	remote.Wait()
	return err
}
