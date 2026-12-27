package main

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/adrianliechti/wingman-agent/pkg/code"
	"github.com/adrianliechti/wingman-agent/pkg/code/agents"
	"github.com/adrianliechti/wingman-agent/pkg/code/remote"
	"github.com/adrianliechti/wingman-agent/pkg/device"
	codetui "github.com/adrianliechti/wingman-agent/pkg/tui/code"
	"github.com/adrianliechti/wingman-agent/server"
)

const deviceTimeout = 10 * time.Second

// remoteName is an agent of another computer: NAME@COMPUTER or NAME@COMPUTER:FOLDER.
type remoteName struct{ agent, computer, folder string }

func parseRemoteName(name string) (remoteName, bool) {
	agent, place, ok := strings.Cut(name, "@")
	computer, folder, _ := strings.Cut(place, ":")
	return remoteName{agent, computer, folder}, ok && computer != ""
}

// newRemoteHost runs an agent of another computer. An existing session brings
// its own folder.
func newRemoteHost(ctx context.Context, workDir string, name remoteName, existing bool) (_ *agentHost, err error) {
	d, devices, err := openDevices(ctx)
	if err != nil {
		return nil, err
	}
	host := &agentHost{devices: devices}
	defer func() {
		if err != nil {
			_ = host.Close()
		}
	}()
	id, err := reachDevice(ctx, d, devices, name.computer)
	if err != nil {
		return nil, err
	}
	computer, err := describeDevice(ctx, devices, id)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", d.NameOf(id), err)
	}
	provider := agents.ID(name.agent)
	if provider == "" {
		provider = code.BuiltinAgentName
	}
	if !slices.ContainsFunc(computer.Agents, func(entry server.AgentEntry) bool { return entry.ID == provider }) {
		return nil, fmt.Errorf("%s has no agent %q", d.NameOf(id), name.agent)
	}
	folder := ""
	if name.folder != "" || !existing {
		if folder, err = remoteFolder(ctx, devices, id, workDir, name.folder); err != nil {
			return nil, fmt.Errorf("%s: %w", d.NameOf(id), err)
		}
	}
	host.agent, err = remote.New(ctx, remote.Config{
		Computer: d.NameOf(id), URL: device.URL(id), Transport: devices.Transport(), Provider: provider, Folder: folder,
	})
	return host, err
}

// remoteFolder opens the folder named, else the one at the same place in the
// home directory there, else a new one.
func remoteFolder(ctx context.Context, devices *device.Client, id device.ID, workDir, folder string) (string, error) {
	open := func(path string) (string, error) {
		ctx, cancel := context.WithTimeout(ctx, deviceTimeout)
		defer cancel()
		var opened struct{ Path string }
		err := server.CallDevice(ctx, devices.Transport(), id, "POST", "/api/computer/folders", map[string]string{"path": path}, &opened)
		return opened.Path, err
	}
	if folder != "" {
		return open(folder)
	}
	if home, err := os.UserHomeDir(); err == nil {
		if rel, err := filepath.Rel(home, workDir); err == nil && rel != "." && filepath.IsLocal(rel) {
			if path, err := open("~/" + filepath.ToSlash(rel)); err == nil {
				return path, nil
			}
		}
	}
	return open("")
}

func describeDevice(ctx context.Context, devices *device.Client, id device.ID) (computer server.Computer, err error) {
	ctx, cancel := context.WithTimeout(ctx, deviceTimeout)
	defer cancel()
	err = server.CallDevice(ctx, devices.Transport(), id, "GET", "/api/computer", nil, &computer)
	return computer, err
}

// reachDevice finds a device by name and makes sure that it is there.
func reachDevice(ctx context.Context, d *device.Device, devices *device.Client, name string) (device.ID, error) {
	// Workers only become known once the relay names those that are online.
	online, err := devices.Online(ctx)
	if err != nil {
		return "", err
	}
	exchange(ctx, devices, d, online)
	id, err := d.Find(name)
	if err != nil {
		return "", err
	}
	if id == d.ID {
		return "", errors.New("that is this computer")
	}
	if !slices.Contains(online, id) {
		return "", fmt.Errorf("%s is offline; run 'wingman host' there", d.NameOf(id))
	}
	return id, nil
}

// listAgents names the agents here and on the computers that are online. With
// an error, the list has those that could be found.
func listAgents(ctx context.Context) ([]codetui.AgentChoice, error) {
	choices := []codetui.AgentChoice{{ID: code.BuiltinAgentName, Name: "Wingman"}}
	external, failed := agents.Available()
	for _, agent := range external {
		choices = append(choices, codetui.AgentChoice{ID: agent.ID, Name: agent.Name})
	}
	d, devices, err := openDevices(ctx)
	if errors.Is(err, device.ErrNoGroup) {
		return choices, failed
	}
	if err != nil {
		return choices, errors.Join(failed, err)
	}
	defer devices.Close()
	online, err := devices.Online(ctx)
	if err != nil {
		return choices, errors.Join(failed, err)
	}
	exchange(ctx, devices, d, online)
	online = slices.DeleteFunc(online, func(id device.ID) bool { return id == d.ID })
	slices.SortFunc(online, func(a, b device.ID) int { return strings.Compare(d.NameOf(a), d.NameOf(b)) })
	found := make([][]codetui.AgentChoice, len(online))
	var calls sync.WaitGroup
	for i, id := range online {
		calls.Go(func() {
			computer, err := describeDevice(ctx, devices, id)
			if err != nil {
				return // it does not let others in
			}
			name, address := d.NameOf(id), d.NameOf(id)
			if other, err := d.Find(name); err != nil || other != id {
				address = string(id)
			}
			for _, agent := range computer.Agents {
				found[i] = append(found[i], codetui.AgentChoice{ID: agent.ID + "@" + address, Name: agent.Name, Computer: name})
			}
		})
	}
	calls.Wait()
	return append(choices, slices.Concat(found...)...), failed
}
