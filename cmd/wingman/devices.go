package main

import (
	"bufio"
	"cmp"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"slices"
	"strconv"
	"strings"
	"sync"
	"text/tabwriter"
	"time"

	"github.com/adrianliechti/go-cli"
	"github.com/adrianliechti/wingman-agent/pkg/device"
	"github.com/adrianliechti/wingman-agent/server"
)

const deviceKeyEnv = "WINGMAN_DEVICE_KEY"

func devicesCommand() *cli.Command {
	name := cli.StringFlag{Name: "name", Usage: "Show this device to the others as `NAME`", DefaultText: "host name"}
	return &cli.Command{
		Name:         "devices",
		Usage:        "Control Wingman on your other computers and containers",
		Description:  "Without a command, list the devices. A device accepts control while 'wingman host --remote' runs on it.",
		ValidateArgs: cli.ExactArgs(0),
		Action:       listDevices,
		Commands: []*cli.Command{
			{
				Name:  "init",
				Usage: "Start a group with this computer as its first device",
				Flags: []cli.Flag{
					cli.StringFlag{Name: "relay", Usage: "Meet at the relay with this `URL`"},
					name,
				},
				ValidateArgs: cli.ExactArgs(0),
				Action: func(ctx context.Context, cmd *cli.Command) error {
					if cmd.String("relay") == "" {
						return errors.New("--relay is required, such as https://relay.example.com")
					}
					d, recovery, err := device.Create(cmd.String("relay"), deviceName(cmd))
					if err != nil {
						return err
					}
					fmt.Fprintf(cmd.Writer, `Group         %s
Recovery key  %s

Save the recovery key in your password manager. It is shown only now, and it
can remove any device, this one included.

Start the relay:      wingman relay --group %s
Add another computer: wingman devices invite
`, d.Group.ID(), recovery, d.Group.ID())
					return nil
				},
			},
			{
				Name:         "invite",
				Usage:        "Print a link that adds one computer, and wait for it",
				Description:  "The new computer can control your devices and add others. For a container, use 'wingman devices worker'.",
				Flags:        []cli.Flag{cli.DurationFlag{Name: "valid", Value: 10 * time.Minute, Usage: "Stop waiting after `DURATION`"}},
				ValidateArgs: cli.ExactArgs(0),
				Action:       inviteDevice,
			},
			{
				Name:         "join",
				Usage:        "Add this computer with a link from 'wingman devices invite'",
				ArgsUsage:    "LINK",
				Flags:        []cli.Flag{name},
				ValidateArgs: cli.ExactArgs(1),
				Action: func(ctx context.Context, cmd *cli.Command) error {
					d, err := device.Join(ctx, cmd.Args().First(), deviceName(cmd))
					if err != nil {
						return err
					}
					fmt.Fprintf(cmd.Writer, "Joined as %s. Run 'wingman devices' to see the others.\n", d.Name)
					return nil
				},
			},
			{
				Name:        "worker",
				Usage:       "Print a key for containers and cloud machines",
				Description: "Pass it as " + deviceKeyEnv + " to 'wingman host'. Any number of machines can use one key. They can be controlled, and control nothing.",
				Flags: []cli.Flag{
					cli.StringFlag{Name: "name", Value: "worker", Usage: "Call the key `NAME`"},
					cli.IntFlag{Name: "days", Value: 90, Usage: "Let the key expire after `N` days, or never with 0"},
				},
				ValidateArgs: cli.ExactArgs(0),
				Action: func(ctx context.Context, cmd *cli.Command) error {
					if cmd.Int("days") < 0 {
						return errors.New("--days must not be negative")
					}
					d, err := device.Open()
					if err != nil {
						return err
					}
					key, err := d.NewWorkerKey(cmd.String("name"), time.Duration(cmd.Int("days"))*24*time.Hour)
					if err != nil {
						return err
					}
					fmt.Fprintln(cmd.Writer, key)
					return nil
				},
			},
			{
				Name:         "connect",
				Usage:        "Offer another device's agents to programs on this computer",
				ArgsUsage:    "NAME",
				Description:  "Opens a local Agent Host Protocol endpoint, for example for VS Code, that ends at the other device.",
				Flags:        []cli.Flag{cli.Option[portNumber]{Name: "port", Usage: "Listen on local port `N`. If the default is busy, use a free port", DefaultText: strconv.Itoa(server.DefaultHostPort)}, cli.StringFlag{Name: "token", Usage: "Require clients to supply `TOKEN`", EnvVar: "WINGMAN_HOST_TOKEN"}},
				ValidateArgs: cli.ExactArgs(1),
				Action:       connectDevice,
			},
			{
				Name:         "remove",
				Usage:        "Take a device, and every device it added, out of the group",
				ArgsUsage:    "NAME",
				Flags:        []cli.Flag{cli.BoolFlag{Name: "recovery", Usage: "Ask for the recovery key, to remove a device that this one did not add"}},
				ValidateArgs: cli.ExactArgs(1),
				Action:       removeDevice,
			},
			{
				Name:         "leave",
				Usage:        "Take this computer out of the group and delete its key",
				Flags:        []cli.Flag{cli.BoolFlag{Name: "force", Aliases: []string{"f"}, Usage: "Leave even if devices that this one added go with it"}},
				ValidateArgs: cli.ExactArgs(0),
				Action:       leaveGroup,
			},
		},
	}
}

func deviceName(cmd *cli.Command) string {
	if name := cmd.String("name"); name != "" {
		return name
	}
	return hostName()
}

func hostName() string {
	name, _ := os.Hostname()
	name, _, _ = strings.Cut(name, ".")
	return cmp.Or(name, "computer")
}

// openDevices connects to the relay as this computer.
func openDevices(ctx context.Context) (*device.Device, *device.Client, error) {
	d, err := device.Open()
	if err != nil {
		return nil, nil, err
	}
	client, err := d.NewClient(ctx)
	if err != nil {
		return nil, nil, err
	}
	return d, client, nil
}

func listDevices(ctx context.Context, cmd *cli.Command) error {
	d, client, err := openDevices(ctx)
	if err != nil {
		return err
	}
	defer client.Close()
	online, offline := client.Online(ctx)
	if errors.Is(offline, device.ErrRemoved) {
		return offline
	}
	exchange(ctx, client, d, online)

	fmt.Fprintf(cmd.Writer, "Group %s\n\n", d.Group.ID())
	table := tabwriter.NewWriter(cmd.Writer, 0, 0, 2, ' ', 0)
	fmt.Fprintln(table, "NAME\tID\tKIND\tSTATE")
	ids := d.Group.Devices()
	slices.SortFunc(ids, func(a, b device.ID) int {
		return cmp.Or(strings.Compare(d.NameOf(a), d.NameOf(b)), strings.Compare(string(a), string(b)))
	})
	for _, id := range ids {
		role, _ := d.Group.Role(id)
		kind, state := "computer", "offline"
		switch role {
		case device.Worker:
			kind = "worker"
		case device.Enroll:
			kind, state = "worker key", "-"
		}
		if slices.Contains(online, id) {
			state = "online"
		} else if offline != nil && role != device.Enroll {
			state = "unknown"
		}
		if id == d.ID && state == "online" {
			state = "online, this one"
		} else if id == d.ID {
			state = "this one"
		}
		fmt.Fprintf(table, "%s\t%s\t%s\t%s\n", d.NameOf(id), id.Short(), kind, state)
	}
	return errors.Join(table.Flush(), offline)
}

// exchange tells devices what this one knows and returns those that heard it.
func exchange(ctx context.Context, client *device.Client, d *device.Device, ids []device.ID) []device.ID {
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	var mu sync.Mutex
	var heard []device.ID
	var calls sync.WaitGroup
	for _, id := range ids {
		if id == d.ID {
			continue
		}
		calls.Go(func() {
			if _, err := client.Exchange(ctx, id); err == nil {
				mu.Lock()
				heard = append(heard, id)
				mu.Unlock()
			}
		})
	}
	calls.Wait()
	return heard
}

func inviteDevice(ctx context.Context, cmd *cli.Command) error {
	d, err := device.Open()
	if err != nil {
		return err
	}
	valid := cmd.Duration("valid")
	if valid <= 0 {
		return errors.New("--valid must be positive")
	}
	waiting, cancel := context.WithTimeout(ctx, valid)
	defer cancel()
	invite, err := d.Invite(waiting)
	if err != nil {
		return err
	}
	fmt.Fprintf(cmd.Writer, "On the other computer, run:\n\n  wingman devices join '%s'\n\n", invite.Link)
	fmt.Fprintf(cmd.Writer, "The link works once, until %s. It gives full control: send it only to yourself.\nWaiting…\n", time.Now().Add(valid).Format("15:04"))
	id, err := invite.Wait()
	if waiting.Err() != nil && ctx.Err() == nil && id == "" {
		return errors.New("nobody used the link in time")
	}
	if err != nil {
		return err
	}
	fmt.Fprintf(cmd.Writer, "Added %s (%s).\n", d.NameOf(id), id.Short())
	return nil
}

func connectDevice(ctx context.Context, cmd *cli.Command) error {
	d, client, err := openDevices(ctx)
	if err != nil {
		return err
	}
	defer client.Close()
	// Workers only become known once the relay names those that are online.
	online, err := client.Online(ctx)
	if err != nil {
		return err
	}
	exchange(ctx, client, d, online)
	id, err := d.Find(cmd.Args().First())
	if err != nil {
		return err
	}
	if !slices.Contains(online, id) {
		return fmt.Errorf("%s is offline; run 'wingman host --remote' there", d.NameOf(id))
	}
	fmt.Fprintf(os.Stderr, "Connected to %s (%s)\n", d.NameOf(id), id.Short())
	return server.ServeRemoteHost(ctx, cmd.Int("port"), cmd.String("token"), device.URL(id), client.Transport())
}

func removeDevice(ctx context.Context, cmd *cli.Command) error {
	d, client, err := openDevices(ctx)
	if err != nil {
		return err
	}
	defer client.Close()
	online, relayErr := client.Online(ctx)
	id, err := d.Find(cmd.Args().First())
	if err != nil {
		return err
	}
	if id == d.ID {
		return errors.New("this is the device itself; use 'wingman devices leave'")
	}
	var recovery string
	if cmd.Bool("recovery") {
		fmt.Fprint(os.Stderr, "Recovery key: ")
		if recovery, err = readLine(cmd.Reader); err != nil {
			return err
		}
	}
	name, dependents := d.NameOf(id), d.Group.Dependents(id)
	removed, _ := d.Group.Role(id)
	if err := d.Remove(id, recovery); err != nil {
		return err
	}
	fmt.Fprintf(cmd.Writer, "Removed %s.\n", name)
	if len(dependents) > 0 && removed == device.Enroll {
		fmt.Fprintln(cmd.Writer, "Its workers stop.")
	} else if len(dependents) > 0 {
		fmt.Fprintf(cmd.Writer, "It had added %s, which must be added again.\n", deviceNames(d, dependents))
	}
	if relayErr == nil {
		relayErr = client.Publish(ctx)
	}
	online = slices.DeleteFunc(online, func(id device.ID) bool { _, ok := d.Group.Role(id); return !ok })
	heard := exchange(ctx, client, d, online)
	var missing []device.ID
	for _, id := range d.Group.Devices() {
		if role, _ := d.Group.Role(id); role == device.Control && id != d.ID && !slices.Contains(heard, id) {
			missing = append(missing, id)
		}
	}
	if len(heard) > 0 {
		fmt.Fprintf(cmd.Writer, "Confirmed by %s.\n", deviceNames(d, heard))
	}
	if len(missing) > 0 && removed == device.Control {
		fmt.Fprintf(cmd.Writer, "Not confirmed by %s. A device that accepts control lets %s in until it hears of this.\n", deviceNames(d, missing), name)
	}
	return relayErr
}

func leaveGroup(ctx context.Context, cmd *cli.Command) error {
	d, client, err := openDevices(ctx)
	if err != nil {
		return err
	}
	defer client.Close()
	if dependents := d.Group.Dependents(d.ID); len(dependents) > 0 && !cmd.Bool("force") {
		return fmt.Errorf("this device added %s, which would leave with it; use --force to go anyway", deviceNames(d, dependents))
	}
	_, relayErr := client.Online(ctx)
	if errors.Is(relayErr, device.ErrRemoved) {
		return d.Forget()
	}
	if err := d.Remove(d.ID, ""); err != nil {
		return err
	}
	if relayErr == nil {
		relayErr = client.Publish(ctx)
	}
	if err := d.Forget(); err != nil {
		return err
	}
	fmt.Fprintln(cmd.Writer, "Left the group and deleted this device's key.")
	if relayErr != nil {
		return fmt.Errorf("the other devices were not told, so remove it there as well: %w", relayErr)
	}
	return nil
}

func deviceNames(d *device.Device, ids []device.ID) string {
	names := make([]string, len(ids))
	for i, id := range ids {
		names[i] = d.NameOf(id)
	}
	return strings.Join(names, ", ")
}

func readLine(in io.Reader) (string, error) {
	line, err := bufio.NewReader(in).ReadString('\n')
	if err != nil && !(errors.Is(err, io.EOF) && line != "") {
		return "", err
	}
	return strings.TrimSpace(line), nil
}

// remoteDevice is the identity under which a host accepts control, if any.
func remoteDevice(remote bool) (d *device.Device, worker bool, err error) {
	if key := os.Getenv(deviceKeyEnv); key != "" {
		// Agents and their commands inherit the environment.
		if err := os.Unsetenv(deviceKeyEnv); err != nil {
			return nil, false, err
		}
		d, err = device.NewWorker(key, hostName())
		return d, true, err
	}
	if !remote {
		return nil, false, nil
	}
	d, err = device.Open()
	return d, false, err
}
