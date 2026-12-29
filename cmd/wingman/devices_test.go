package main

import (
	"bytes"
	"errors"
	"net/http/httptest"
	"os"
	"strings"
	"testing"

	"github.com/adrianliechti/wingman-agent/internal/testenv"
	"github.com/adrianliechti/wingman-agent/pkg/device"
)

func runRelay(t *testing.T, input string, args ...string) (string, error) {
	t.Helper()
	app := command()
	var out bytes.Buffer
	app.Writer, app.Reader = &out, strings.NewReader(input+"\n")
	err := app.RunArgs(t.Context(), append([]string{"relay"}, args...))
	return strings.TrimSpace(out.String()), err
}

func relayTestServer(t *testing.T) (url, password string) {
	t.Helper()
	relay := device.NewRelay()
	server := httptest.NewServer(relay)
	t.Cleanup(func() { relay.Close(); server.Close() })
	password, err := runRelay(t, "", "password")
	if err != nil {
		t.Fatal(err)
	}
	return server.URL, password
}

func TestRelayJoinListRemove(t *testing.T) {
	url, password := relayTestServer(t)
	homeDir, officeDir := t.TempDir(), t.TempDir()
	at := func(dir string) { t.Setenv("WINGMAN_HOME", dir) }

	at(homeDir)
	if _, err := runRelay(t, "", "list"); err != device.ErrNoGroup {
		t.Fatalf("list before joining: %v", err)
	}
	for _, attempt := range []struct {
		input string
		args  []string
	}{
		{password, []string{"join"}},
		{"hunter2", []string{"join", url}},
		{"", []string{"join", url}},
		{password, []string{"join", "http://relay.example.com"}},
	} {
		if _, err := runRelay(t, attempt.input, attempt.args...); err == nil {
			t.Errorf("accepted %q with password %q", attempt.args, attempt.input)
		}
	}
	if out, err := runRelay(t, password, "join", url, "--name", "home"); err != nil || !strings.Contains(out, "first one") {
		t.Fatalf("%v\n%s", err, out)
	}

	at(officeDir)
	out, err := runRelay(t, password, "join", url, "--name", "office", "--client")
	if err != nil || strings.Contains(out, "first one") || !strings.Contains(out, "client") {
		t.Fatalf("%v\n%s", err, out)
	}
	if d, worker, err := remoteDevice(); d != nil || worker || err != nil {
		t.Fatal("a client would let others in", err)
	}
	if _, err := runRelay(t, "", "remove", "office"); err != nil {
		t.Fatalf("could not leave: %v", err)
	}
	if _, err := device.Open(); err != device.ErrNoGroup {
		t.Fatalf("the key is still there: %v", err)
	}

	if _, err := runRelay(t, password, "join", url, "--name", "office"); err != nil {
		t.Fatal(err)
	}
	if d, worker, err := remoteDevice(); d == nil || worker || err != nil {
		t.Fatal("a computer that joined does not let others in", err)
	}
	office, err := device.Open()
	if err != nil {
		t.Fatal(err)
	}
	at(homeDir)
	if out, err := runRelay(t, "", "remove", office.ID.Short()); err == nil {
		t.Fatalf("removed another device without the password\n%s", out)
	}
	if _, err := runRelay(t, password, "remove", office.ID.Short()); err != nil {
		t.Fatal(err)
	}
	at(officeDir)
	if _, err := runRelay(t, "", "list"); err != device.ErrRemoved {
		t.Fatalf("the office still belongs: %v", err)
	}
	if _, err := runRelay(t, password, "join", url); err != nil {
		t.Fatalf("a removed computer could not join again: %v", err)
	}
}

func TestWorkerKeyLeavesTheEnvironment(t *testing.T) {
	url, password := relayTestServer(t)
	testenv.WingmanHome(t)
	if _, err := runRelay(t, password, "join", url); err != nil {
		t.Fatal(err)
	}
	if _, err := runRelay(t, password, "worker", "ci", "--days", "0"); err == nil {
		t.Fatal("made a key that is not valid")
	}
	key, err := runRelay(t, password, "worker", "ci")
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv(deviceKeyEnv, key)
	testenv.WingmanHome(t) // a container has no state of its own
	d, worker, err := remoteDevice()
	if err != nil || !worker {
		t.Fatal(worker, err)
	}
	if role, _ := d.Group.Role(d.ID); role != device.Worker {
		t.Fatalf("role %q", role)
	}
	if _, ok := os.LookupEnv(deviceKeyEnv); ok {
		t.Fatal("agents would inherit the key")
	}
	if d, _, err := remoteDevice(); d != nil || err != nil {
		t.Fatal("a computer that never joined lets others in", err)
	}
}

func TestRelayCanBeTurnedOff(t *testing.T) {
	url, password := relayTestServer(t)
	testenv.WingmanHome(t)
	const setting = "WINGMAN_RELAY"
	t.Setenv(setting, "off")
	if _, err := runRelay(t, password, "join", url); !errors.Is(err, device.ErrDisabled) {
		t.Fatalf("join: %v", err)
	}
	t.Setenv(setting, "")
	if _, err := runRelay(t, password, "join", url); err != nil {
		t.Fatal(err)
	}
	key, err := runRelay(t, password, "worker", "ci")
	if err != nil {
		t.Fatal(err)
	}

	t.Setenv(setting, "off")
	for _, args := range [][]string{{"list"}, {"connect", "home"}, {"worker", "ci"}} {
		if _, err := runRelay(t, password, args...); !errors.Is(err, device.ErrDisabled) {
			t.Errorf("%q: %v", args, err)
		}
	}
	if d, _, err := remoteDevice(); d != nil || err != nil {
		t.Fatalf("the host lets others in, or does not start: %v", err)
	}
	if choices, err := listAgents(t.Context()); len(choices) == 0 || err != nil {
		t.Fatalf("local agents: %v, %v", choices, err)
	}
	t.Setenv(deviceKeyEnv, key)
	if _, _, err := remoteDevice(); !errors.Is(err, device.ErrDisabled) {
		t.Fatalf("worker: %v", err)
	}
	if _, ok := os.LookupEnv(deviceKeyEnv); ok {
		t.Fatal("agents would inherit the key")
	}

	t.Setenv(setting, "")
	if _, err := device.Open(); err != nil {
		t.Fatalf("the device did not stay a member: %v", err)
	}
}
