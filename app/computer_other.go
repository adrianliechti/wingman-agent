//go:build !darwin || !cgo

package main

import "github.com/adrianliechti/wingman-agent/server"

// Without a native window backend the picker offers only an isolated page.
var computerTargets func() ([]server.ComputerTarget, error)

func runDesktopHost(args []string) error { return runHost(args) }
