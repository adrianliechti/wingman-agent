package main

import (
	"slices"
	"testing"

	"github.com/adrianliechti/wingman-agent/pkg/device"
	"github.com/adrianliechti/wingman-agent/pkg/harness"
	codetui "github.com/adrianliechti/wingman-agent/pkg/tui/code"
)

func TestDeviceSourceJoinsListsAndRemoves(t *testing.T) {
	url, password := relayTestServer(t)
	homeDir, officeDir := t.TempDir(), t.TempDir()
	at := func(dir string) { t.Setenv("WINGMAN_HOME", dir) }
	source := deviceSource()
	list := func() codetui.DeviceGroup {
		t.Helper()
		group, err := source.List(t.Context())
		if err != nil {
			t.Fatal(err)
		}
		return group
	}

	at(homeDir)
	if group := list(); group.Joined {
		t.Fatalf("%+v before joining", group)
	}
	if err := source.Join(t.Context(), url, "hunter2", "home", false); err == nil {
		t.Fatal("accepted a password that is not random")
	}
	if err := source.Join(t.Context(), url, password, "home", false); err != nil {
		t.Fatal(err)
	}
	at(officeDir)
	if err := source.Join(t.Context(), url, password, "office", true); err != nil {
		t.Fatal(err)
	}
	office := list()
	if !office.Joined || !office.Client || len(office.Devices) != 2 || !office.Devices[0].This || office.Devices[0].Name != "office" {
		t.Fatalf("%+v", office)
	}
	id := office.Devices[0].ID

	at(homeDir)
	if group := list(); group.Client || !slices.ContainsFunc(group.Devices, func(d codetui.DeviceChoice) bool { return d.ID == id && d.Kind == "client" }) {
		t.Fatalf("%+v", group)
	}
	if _, err := source.Remove(t.Context(), id, ""); err == nil {
		t.Fatal("removed another device without the password")
	}
	if _, err := source.Remove(t.Context(), id, password); err != nil {
		t.Fatal(err)
	}
	if group := list(); len(group.Devices) != 1 {
		t.Fatalf("%+v", group)
	}

	at(officeDir)
	if group, err := source.List(t.Context()); err != device.ErrRemoved || group.Joined {
		t.Fatalf("%+v, %v", group, err)
	}
	if err := source.Join(t.Context(), url, password, "office", false); err != nil {
		t.Fatalf("could not join again: %v", err)
	}
	if _, err := source.Remove(t.Context(), list().Devices[0].ID, ""); err != nil {
		t.Fatalf("could not leave: %v", err)
	}
	if group := list(); group.Joined {
		t.Fatalf("%+v after leaving", group)
	}
}

func TestSessionsReopenAfterARestart(t *testing.T) {
	remoteTestHome(t) // for its model
	wd := t.TempDir()
	first, err := openAgentSession(t.Context(), wd, tuiOptions{})
	if err != nil {
		t.Fatal(err)
	}
	unused := first.sessionID
	used, err := first.host.agent.NewSession(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	turn, err := first.host.agent.Send(t.Context(), used, []harness.Content{{Text: "hello"}})
	if err != nil {
		t.Fatal(err)
	}
	for _, err := range turn {
		if err != nil {
			t.Fatal(err)
		}
	}
	if err := first.host.Close(); err != nil {
		t.Fatal(err)
	}
	for id, hasMessages := range map[string]bool{used: true, unused: false} {
		opened, err := openAgentSession(t.Context(), wd, tuiOptions{SessionID: id})
		if err != nil {
			t.Fatal(err)
		}
		if opened.sessionID != id || (len(opened.host.agent.Messages(id)) > 0) != hasMessages {
			t.Errorf("opened %s for %s, want messages: %t", opened.sessionID, id, hasMessages)
		}
		if err := opened.host.Close(); err != nil {
			t.Fatal(err)
		}
	}
}
