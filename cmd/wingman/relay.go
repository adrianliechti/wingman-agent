package main

import (
	"context"
	"fmt"
	"os"
	"strconv"

	"github.com/adrianliechti/go-cli"
	"github.com/adrianliechti/wingman-agent/pkg/device"
	"github.com/adrianliechti/wingman-agent/server"
)

func relayCommand() *cli.Command {
	return &cli.Command{
		Name:        "relay",
		Category:    "Services",
		Usage:       "Use Wingman on your other computers and containers",
		Description: "Without a command, run the relay through which your environments, which are computers and containers, reach each other. Those with the same password see each other. The relay cannot read what they send, never gets a password, and stores nothing. Run it behind an HTTPS gateway that keeps the Host header and forwards WebSockets.",
		Flags: []cli.Flag{
			cli.Option[portNumber]{Name: "port", Value: 8080, Usage: "Listen for HTTP on port `N`", ActionOnly: true},
		},
		ValidateArgs: cli.ExactArgs(0),
		Action: func(ctx context.Context, cmd *cli.Command) error {
			port := cmd.Int("port")
			fmt.Fprintf(os.Stderr, "Wingman relay listening on port %d\n", port)
			return device.NewRelay().ListenAndServe(ctx, port)
		},
		Commands: []*cli.Command{
			{
				Name:         "password",
				Usage:        "Make a password for your environments",
				ValidateArgs: cli.ExactArgs(0),
				Action: func(_ context.Context, cmd *cli.Command) error {
					fmt.Fprintln(cmd.Writer, device.NewPassword())
					fmt.Fprintln(os.Stderr, "Keep it in your password manager. Whoever has it can use your computers.")
					return nil
				},
			},
			{
				Name:        "join",
				Usage:       "Join the environments that share your password",
				ArgsUsage:   "URL",
				Description: "Asks for the password. Your other computers can then use this one while the desktop app or 'wingman host' runs on it.",
				Flags: []cli.Flag{
					cli.BoolFlag{Name: "client", Usage: "Use the others from here, but do not let them use this computer"},
					cli.StringFlag{Name: "name", Usage: "Show this computer to the others as `NAME`", DefaultText: "host name"},
				},
				ValidateArgs: cli.ExactArgs(1),
				Action:       joinRelay,
			},
			{
				Name:         "list",
				Usage:        "List your environments and their agents",
				ValidateArgs: cli.ExactArgs(0),
				Action:       listDevices,
			},
			{
				Name:        "connect",
				Usage:       "Offer another environment's agents to programs on this computer",
				ArgsUsage:   "NAME",
				Description: "Opens a local Agent Host Protocol endpoint, for example for VS Code, that ends there.",
				Flags: []cli.Flag{
					cli.Option[portNumber]{Name: "port", Usage: "Listen on local port `N`. If the default is busy, use a free port", DefaultText: strconv.Itoa(server.DefaultHostPort)},
					cli.StringFlag{Name: "token", Usage: "Require clients to supply `TOKEN`", EnvVar: "WINGMAN_HOST_TOKEN"},
				},
				ValidateArgs: cli.ExactArgs(1),
				Action:       connectDevice,
			},
			{
				Name:         "remove",
				Usage:        "Remove an environment, or take this computer out",
				ArgsUsage:    "NAME",
				Description:  "Asks for the password to remove another one.",
				ValidateArgs: cli.ExactArgs(1),
				Action:       removeDevice,
			},
			{
				Name:        "worker",
				Usage:       "Make a key for containers",
				ArgsUsage:   "NAME",
				Description: "Asks for the password and prints a key. Pass it as " + deviceKeyEnv + " to 'wingman host' in any number of containers. Your computers can use them, and they can use nothing.",
				Flags: []cli.Flag{
					cli.IntFlag{Name: "days", Value: 90, Usage: "Let the key expire after `N` days"},
				},
				ValidateArgs: cli.ExactArgs(1),
				Action:       newWorkerKey,
			},
		},
	}
}
