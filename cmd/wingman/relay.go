package main

import (
	"context"
	"fmt"
	"os"

	"github.com/adrianliechti/go-cli"
	"github.com/adrianliechti/wingman-agent/pkg/device"
)

func relayCommand() *cli.Command {
	return &cli.Command{
		Name:        "relay",
		Category:    "Services",
		Usage:       "Run the relay through which your devices reach each other",
		Description: "The relay sees who connects to whom, but neither content nor names, and cannot add devices. It keeps no secrets and no data. Run it behind an HTTPS gateway that keeps the Host header and forwards WebSockets.",
		Flags: []cli.Flag{
			cli.StringSliceFlag{Name: "group", Aliases: []string{"g"}, Usage: "Serve the group with this `ID` (repeatable)", EnvVar: "WINGMAN_RELAY_GROUPS"},
			cli.Option[portNumber]{Name: "port", Value: 8080, Usage: "Listen for HTTP on port `N`"},
		},
		ValidateArgs: cli.ExactArgs(0),
		Action: func(ctx context.Context, cmd *cli.Command) error {
			var groups []device.ID
			for _, text := range cmd.StringSlice("group") {
				id, err := device.ParseID(text)
				if err != nil {
					return fmt.Errorf("invalid group ID %q (see 'wingman devices')", text)
				}
				groups = append(groups, id)
			}
			relay, err := device.NewRelay(groups)
			if err != nil {
				return err
			}
			port := cmd.Int("port")
			fmt.Fprintf(os.Stderr, "Wingman relay listening on port %d\n", port)
			return relay.ListenAndServe(ctx, port)
		},
	}
}
