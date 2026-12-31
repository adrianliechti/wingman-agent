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
	"strings"
	"text/tabwriter"
	"time"

	"github.com/adrianliechti/go-cli"
	"github.com/adrianliechti/wingman-agent/pkg/device"
	"github.com/adrianliechti/wingman-agent/server"
	"golang.org/x/term"
)

const deviceKeyEnv = "WINGMAN_DEVICE_KEY"

func joinRelay(ctx context.Context, cmd *cli.Command) error {
	password, err := askPassword(ctx, cmd)
	if err != nil {
		return err
	}
	role := device.Control
	if cmd.Bool("client") {
		role = device.ClientOnly
	}
	joined, err := device.Join(ctx, cmd.Args().First(), password, cmp.Or(cmd.String("name"), server.ComputerName()), role)
	if err != nil {
		return err
	}
	fmt.Fprintf(cmd.Writer, "Joined as %s.\n", joined.Name)
	if role == device.Control {
		fmt.Fprintln(cmd.Writer, "Your other devices can use this one while the desktop app or 'wingman host' runs on it.")
	}
	if len(joined.Group.Devices()) == 1 {
		fmt.Fprintln(cmd.Writer, "It is the first one with this password. Join the others in the same way.")
		return nil
	}
	fmt.Fprintln(cmd.Writer)
	return listDevices(ctx, cmd)
}

func newWorkerKey(ctx context.Context, cmd *cli.Command) error {
	d, err := device.Open()
	if err != nil {
		return err
	}
	if cmd.Int("days") <= 0 {
		return errors.New("--days must be positive")
	}
	password, err := askPassword(ctx, cmd)
	if err != nil {
		return err
	}
	key, err := d.NewWorkerKey(password, cmd.Args().First(), time.Duration(cmd.Int("days"))*24*time.Hour)
	if err != nil {
		return err
	}
	fmt.Fprintln(cmd.Writer, key)
	return nil
}

// openDevices connects to the relay as this computer.
func openDevices(ctx context.Context) (*device.Client, error) {
	d, err := device.Open()
	if err != nil {
		return nil, err
	}
	return d.NewClient(ctx)
}

func listDevices(ctx context.Context, cmd *cli.Command) error {
	client, err := openDevices(ctx)
	if err != nil {
		return err
	}
	defer client.Close()
	list, offline := server.ListDevices(ctx, client)
	if errors.Is(offline, device.ErrRemoved) {
		return offline
	}
	table := tabwriter.NewWriter(cmd.Writer, 0, 0, 2, ' ', 0)
	fmt.Fprintln(table, "NAME\tID\tKIND\tSTATE\tAGENTS")
	for _, entry := range list {
		state := "offline"
		switch {
		case entry.Online:
			state = "online"
		case entry.Kind == "client" || entry.Kind == "key":
			state = "-"
		case offline != nil:
			state = "unknown"
		}
		if entry.This {
			state = "this one"
		}
		var agents []string
		for _, agent := range entry.Agents {
			agents = append(agents, agent.ID)
		}
		fmt.Fprintf(table, "%s\t%s\t%s\t%s\t%s\n", entry.Name, device.ID(entry.ID).Short(), entry.Kind, state, strings.Join(agents, ", "))
	}
	return errors.Join(table.Flush(), offline)
}

// reachDevice finds a device by name and makes sure that it is there.
func reachDevice(ctx context.Context, client *device.Client, name string) (device.ID, error) {
	d := client.Device()
	online, err := client.Online(ctx)
	if err != nil {
		return "", err
	}
	client.Meet(ctx, online) // which tells the names
	id, err := d.Find(name)
	if err != nil {
		return "", err
	}
	if id == d.ID {
		return "", errors.New("that is this device")
	}
	if !slices.Contains(online, id) {
		return "", fmt.Errorf("%s is offline; run 'wingman host' or the desktop app there", d.NameOf(id))
	}
	return id, nil
}

func connectDevice(ctx context.Context, cmd *cli.Command) error {
	client, err := openDevices(ctx)
	if err != nil {
		return err
	}
	defer client.Close()
	id, err := reachDevice(ctx, client, cmd.Args().First())
	if err != nil {
		return err
	}
	fmt.Fprintf(os.Stderr, "Connected to %s (%s)\n", client.Device().NameOf(id), id.Short())
	return server.ServeRemoteHost(ctx, cmd.Int("port"), cmd.String("token"), device.URL(id), client.Transport())
}

func removeDevice(ctx context.Context, cmd *cli.Command) error {
	client, err := openDevices(ctx)
	if err != nil {
		return err
	}
	defer client.Close()
	d, target := client.Device(), cmd.Args().First()
	if online, err := client.Online(ctx); errors.Is(err, device.ErrRemoved) {
		if !strings.EqualFold(target, d.Name) {
			return err
		}
		return forgetGroup(cmd, d.Forget())
	} else {
		client.Meet(ctx, online) // which tells the names
	}
	id, err := d.Find(target)
	if err != nil {
		return err
	}
	name := d.NameOf(id)
	role, _ := d.Group.Role(id)
	var password string
	if id != d.ID {
		if password, err = askPassword(ctx, cmd); err != nil {
			return err
		}
	}
	confirmed, untold, err := client.Remove(ctx, id, password)
	if id == d.ID {
		if err := forgetGroup(cmd, err); err != nil {
			return err
		}
		if untold != nil {
			return fmt.Errorf("the others were not told, so remove it there as well: %w", untold)
		}
		return nil
	}
	if err != nil {
		return err
	}
	fmt.Fprintf(cmd.Writer, "Removed %s.\n", name)
	if len(confirmed) > 0 {
		fmt.Fprintf(cmd.Writer, "Confirmed by %s.\n", deviceNames(d, confirmed))
	}
	if warning := unconfirmed(d, name, role, confirmed); warning != "" {
		fmt.Fprintln(cmd.Writer, warning)
	}
	return untold
}

// unconfirmed names the devices that would still let a removed one in.
func unconfirmed(d *device.Device, name string, role device.Role, confirmed []device.ID) string {
	if role != device.Control && role != device.ClientOnly {
		return ""
	}
	var missing []device.ID
	for _, other := range d.Group.Devices() {
		if role, _ := d.Group.Role(other); (role == device.Control || role == device.Worker) && other != d.ID && !slices.Contains(confirmed, other) {
			missing = append(missing, other)
		}
	}
	if len(missing) == 0 {
		return ""
	}
	return fmt.Sprintf("Not confirmed by %s, which would let %s in until it hears of this.", deviceNames(d, missing), name)
}

func forgetGroup(cmd *cli.Command, err error) error {
	if err != nil {
		return err
	}
	fmt.Fprintln(cmd.Writer, "This device left, and its key is deleted.")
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

// askPassword reads it from a terminal without showing it, or from a pipe.
func askPassword(ctx context.Context, cmd *cli.Command) (string, error) {
	in, ok := cmd.Reader.(*os.File)
	if !ok || !term.IsTerminal(int(in.Fd())) {
		return readLine(cmd.Reader)
	}
	before, err := term.GetState(int(in.Fd()))
	if err != nil {
		return "", err
	}
	defer func() { _ = term.Restore(int(in.Fd()), before) }()
	fmt.Fprint(os.Stderr, "Password: ")
	defer fmt.Fprintln(os.Stderr)
	type result struct {
		text []byte
		err  error
	}
	answer := make(chan result, 1)
	go func() { text, err := term.ReadPassword(int(in.Fd())); answer <- result{text, err} }()
	select {
	case r := <-answer:
		return string(r.text), r.err
	case <-ctx.Done():
		return "", ctx.Err()
	}
}

// remoteDevice is the identity under which others may use this host, if any.
func remoteDevice() (d *device.Device, worker bool, err error) {
	if key := os.Getenv(deviceKeyEnv); key != "" {
		// Agents and their commands inherit the environment.
		if err := os.Unsetenv(deviceKeyEnv); err != nil {
			return nil, false, err
		}
		d, err = device.NewWorker(key, server.ComputerName())
		return d, true, err
	}
	d, err = device.Open()
	if errors.Is(err, device.ErrNoGroup) || errors.Is(err, device.ErrDisabled) {
		return nil, false, nil
	}
	if err != nil {
		return nil, false, err
	}
	if role, ok := d.Group.Role(d.ID); ok && role != device.Control {
		return nil, false, nil
	}
	return d, false, nil
}
