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
	"sync"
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
	joined, err := device.Join(ctx, cmd.Args().First(), password, cmp.Or(cmd.String("name"), hostName()), role)
	if err != nil {
		return err
	}
	fmt.Fprintf(cmd.Writer, "Joined as %s.\n", joined.Name)
	if role == device.Control {
		fmt.Fprintln(cmd.Writer, "Your other devices can use this computer while 'wingman host' runs on it.")
	}
	if len(joined.Group.Devices()) == 1 {
		fmt.Fprintln(cmd.Writer, "It is the first device with this password. Join the others in the same way.")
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
		case device.ClientOnly:
			kind, state = "client", "-"
		case device.Worker:
			kind = "worker"
		case device.Enroll:
			kind, state = "worker key", "-"
		}
		if slices.Contains(online, id) {
			state = "online"
		} else if offline != nil && state == "offline" {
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
		return fmt.Errorf("%s is offline; run 'wingman host' there", d.NameOf(id))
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
	if errors.Is(relayErr, device.ErrRemoved) {
		if !strings.EqualFold(cmd.Args().First(), d.Name) {
			return relayErr
		}
		return forgetGroup(cmd, d)
	}
	id, err := d.Find(cmd.Args().First())
	if err != nil {
		return err
	}
	name := d.NameOf(id)
	removed, _ := d.Group.Role(id)
	var password string
	if id != d.ID {
		if password, err = askPassword(ctx, cmd); err != nil {
			return err
		}
	}
	if err := d.Remove(id, password); err != nil {
		return err
	}
	if relayErr == nil {
		relayErr = client.Publish(ctx)
	}
	if id == d.ID {
		if err := forgetGroup(cmd, d); err != nil {
			return err
		}
		if relayErr != nil {
			return fmt.Errorf("the other devices were not told, so remove it there as well: %w", relayErr)
		}
		return nil
	}
	fmt.Fprintf(cmd.Writer, "Removed %s.\n", name)
	online = slices.DeleteFunc(online, func(id device.ID) bool { _, ok := d.Group.Role(id); return !ok })
	heard := exchange(ctx, client, d, online)
	var missing []device.ID
	for _, id := range d.Group.Devices() {
		if role, _ := d.Group.Role(id); (role == device.Control || role == device.Worker) && id != d.ID && !slices.Contains(heard, id) {
			missing = append(missing, id)
		}
	}
	if len(heard) > 0 {
		fmt.Fprintf(cmd.Writer, "Confirmed by %s.\n", deviceNames(d, heard))
	}
	if len(missing) > 0 && (removed == device.Control || removed == device.ClientOnly) {
		fmt.Fprintf(cmd.Writer, "Not confirmed by %s, which would let %s in until it hears of this.\n", deviceNames(d, missing), name)
	}
	return relayErr
}

func forgetGroup(cmd *cli.Command, d *device.Device) error {
	if err := d.Forget(); err != nil {
		return err
	}
	fmt.Fprintln(cmd.Writer, "This computer left, and its key is deleted.")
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
		d, err = device.NewWorker(key, hostName())
		return d, true, err
	}
	d, err = device.Open()
	if errors.Is(err, device.ErrNoGroup) {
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
