package main

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/adrianliechti/wingman-agent/pkg/code"
	"github.com/adrianliechti/wingman-agent/pkg/code/agents"
	"github.com/adrianliechti/wingman-agent/pkg/code/remote"
	"github.com/adrianliechti/wingman-agent/pkg/device"
	codetui "github.com/adrianliechti/wingman-agent/pkg/tui/code"
	"github.com/adrianliechti/wingman-agent/server"
)

// remoteName is an agent of another computer: NAME@DEVICE or NAME@DEVICE:FOLDER.
type remoteName struct{ agent, computer, folder string }

func parseRemoteName(name string) (remoteName, bool) {
	agent, place, ok := strings.Cut(name, "@")
	computer, folder, _ := strings.Cut(place, ":")
	return remoteName{agent, computer, folder}, ok && computer != ""
}

// newRemoteHost runs an agent of another computer. An existing session brings
// its own folder.
func newRemoteHost(ctx context.Context, workDir string, name remoteName, existing, tui bool) (_ *agentHost, err error) {
	devices, err := openDevices(ctx)
	if err != nil {
		return nil, err
	}
	host := &agentHost{devices: devices}
	defer func() {
		if err != nil {
			_ = host.Close()
		}
	}()
	id, err := reachDevice(ctx, devices, name.computer)
	if err != nil {
		return nil, err
	}
	computer, folder := devices.Device().NameOf(id), ""
	if name.folder != "" || !existing {
		if folder, err = remoteFolder(ctx, devices, id, workDir, name.folder); err != nil {
			return nil, fmt.Errorf("%s: %w", computer, err)
		}
	}
	agent, err := remote.New(ctx, remote.Config{
		Computer: computer, URL: device.URL(id), Transport: devices.Transport(), Provider: cmp.Or(agents.ID(name.agent), code.BuiltinAgentName), Folder: folder,
		TUI: tui,
	})
	if err != nil {
		return nil, err // not a nil agent in the interface
	}
	host.agent = agent
	return host, nil
}

// remoteFolder opens the folder named, else the one at the same place in the
// home directory there, else a new one.
func remoteFolder(ctx context.Context, devices *device.Client, id device.ID, workDir, folder string) (string, error) {
	open := func(path string) (string, error) {
		ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
		defer cancel()
		var opened struct{ Path string }
		err := server.CallDevice(ctx, devices, id, "POST", "/api/computer/folders", map[string]string{"path": path}, &opened)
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

// listAgents names the agents here and on the computers that are online. With
// an error, the list has those that could be found.
func listAgents(ctx context.Context) ([]codetui.AgentChoice, error) {
	var choices []codetui.AgentChoice
	local, failed := server.AvailableAgents()
	for _, agent := range local {
		choices = append(choices, codetui.AgentChoice{ID: agent.ID, Name: agent.Name})
	}
	devices, err := openDevices(ctx)
	if errors.Is(err, device.ErrNoGroup) || errors.Is(err, device.ErrDisabled) {
		return choices, failed
	}
	if err != nil {
		return choices, errors.Join(failed, err)
	}
	defer devices.Close()
	list, err := server.ListDevices(ctx, devices)
	for _, entry := range list {
		if entry.This {
			continue
		}
		address := entry.Name
		if id, err := devices.Device().Find(address); err != nil || string(id) != entry.ID {
			address = entry.ID
		}
		for _, agent := range entry.Agents {
			choices = append(choices, codetui.AgentChoice{ID: agent.ID + "@" + address, Name: agent.Name, Computer: entry.Name})
		}
	}
	return choices, errors.Join(failed, err)
}
