//go:build !darwin || !cgo

package main

import (
	"context"

	"github.com/adrianliechti/wingman-agent/server"
)

// Without a native picker the Computer tab has no desktop to share.
var computerPicker func(context.Context) (server.DesktopSurface, error)

func runDesktopHost(args []string) error { return runHost(args) }
