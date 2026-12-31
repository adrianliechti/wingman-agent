package main

import (
	"context"
	"errors"
	"strings"

	"github.com/adrianliechti/wingman-agent/pkg/device"
	codetui "github.com/adrianliechti/wingman-agent/pkg/tui/code"
	"github.com/adrianliechti/wingman-agent/server"
)

// deviceSource gives the settings of the terminal UI what 'wingman relay' does.
func deviceSource() codetui.DeviceSource {
	return codetui.DeviceSource{
		Name:        server.ComputerName,
		NewPassword: device.NewPassword,
		List:        listDeviceGroup,
		Join: func(ctx context.Context, relay, password, name string, client bool) error {
			role := device.Control
			if client {
				role = device.ClientOnly
			}
			_, err := device.Join(ctx, strings.TrimSpace(relay), password, name, role)
			return err
		},
		Remove: removeFromGroup,
	}
}

func listDeviceGroup(ctx context.Context) (codetui.DeviceGroup, error) {
	client, err := openDevices(ctx)
	if errors.Is(err, device.ErrNoGroup) {
		return codetui.DeviceGroup{}, nil
	}
	if err != nil {
		return codetui.DeviceGroup{}, err
	}
	defer client.Close()
	list, err := server.ListDevices(ctx, client)
	if errors.Is(err, device.ErrRemoved) {
		return codetui.DeviceGroup{}, err // it can join again
	}
	self := client.Device()
	role, _ := self.Group.Role(self.ID)
	group := codetui.DeviceGroup{Joined: true, Relay: self.Relay(), Client: role == device.ClientOnly}
	for _, entry := range list {
		choice := codetui.DeviceChoice{ID: entry.ID, Name: entry.Name, Kind: entry.Kind, This: entry.This, Online: entry.Online}
		for _, agent := range entry.Agents {
			choice.Agents = append(choice.Agents, agent.Name)
		}
		group.Devices = append(group.Devices, choice)
	}
	return group, err
}

func removeFromGroup(ctx context.Context, target, password string) (warning string, err error) {
	client, err := openDevices(ctx)
	if err != nil {
		return "", err
	}
	defer client.Close()
	d, id := client.Device(), device.ID(target)
	online, err := client.Online(ctx)
	if errors.Is(err, device.ErrRemoved) {
		if id == d.ID {
			return "", d.Forget()
		}
		return "", err
	}
	client.Meet(ctx, online)
	name := d.NameOf(id)
	role, _ := d.Group.Role(id)
	confirmed, untold, err := client.Remove(ctx, id, password)
	if err != nil {
		return "", err
	}
	if untold != nil {
		return "The relay was not told, so remove it on the other devices as well: " + untold.Error(), nil
	}
	if id == d.ID {
		return "", nil
	}
	return unconfirmed(d, name, role, confirmed), nil
}
