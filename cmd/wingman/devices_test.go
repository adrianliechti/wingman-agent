package main

import (
	"bytes"
	"context"
	"os"
	"strings"
	"testing"

	"github.com/adrianliechti/wingman-agent/internal/testenv"
	"github.com/adrianliechti/wingman-agent/pkg/device"
)

func runDevices(t *testing.T, input string, args ...string) (string, error) {
	t.Helper()
	app := command()
	var out bytes.Buffer
	app.Writer, app.Reader = &out, strings.NewReader(input)
	err := app.RunArgs(t.Context(), append([]string{"devices"}, args...))
	return out.String(), err
}

func TestDevicesStartAGroupOnce(t *testing.T) {
	testenv.WingmanHome(t)
	if _, err := runDevices(t, ""); err != device.ErrNoGroup {
		t.Fatalf("list without a group: %v", err)
	}
	for _, args := range [][]string{{"init"}, {"init", "--relay", "http://relay.example.com"}, {"join"}, {"join", "https://relay.example.com"}, {"worker", "--days", "-1"}, {"invite", "--valid", "0s"}} {
		if _, err := runDevices(t, "", args...); err == nil {
			t.Errorf("accepted %q", args)
		}
	}
	out, err := runDevices(t, "", "init", "--relay", "https://relay.example.com", "--name", "home")
	if err != nil {
		t.Fatal(err)
	}
	d, err := device.Open()
	if err != nil || d.Name != "home" || !strings.Contains(out, "wingman relay --group "+string(d.Group.ID())) {
		t.Fatalf("%v\n%s", err, out)
	}
	if _, err := runDevices(t, "", "init", "--relay", "https://relay.example.com"); err == nil {
		t.Fatal("replaced the device's key")
	}
}

func TestWorkerKeyLeavesTheEnvironment(t *testing.T) {
	testenv.WingmanHome(t)
	if _, err := runDevices(t, "", "init", "--relay", "https://relay.example.com"); err != nil {
		t.Fatal(err)
	}
	key, err := runDevices(t, "", "worker", "--name", "ci")
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv(deviceKeyEnv, key)
	d, worker, err := remoteDevice(false)
	if err != nil || !worker {
		t.Fatal(worker, err)
	}
	if role, _ := d.Group.Role(d.ID); role != device.Worker {
		t.Fatalf("role %q", role)
	}
	if _, ok := os.LookupEnv(deviceKeyEnv); ok {
		t.Fatal("agents would inherit the key")
	}
	if d, _, err := remoteDevice(false); d != nil || err != nil {
		t.Fatal("remote control must be asked for", err)
	}
}

func TestRelayNeedsAGroup(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	for _, args := range [][]string{{"relay"}, {"relay", "--group", "nonsense"}} {
		app := command()
		if err := app.RunArgs(ctx, args); err == nil {
			t.Errorf("%q started", args)
		}
	}
}
