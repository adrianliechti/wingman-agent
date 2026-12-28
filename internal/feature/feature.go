// Package feature decides which optional features are turned off. It is the one
// place to ask, so that other sources than the environment can be added here.
package feature

import (
	"os"
	"strings"
)

// Feature is named like its variable: WINGMAN_<name>=off turns it off.
type Feature string

const (
	Shell Feature = "SHELL"
	Voice Feature = "VOICE"
	// Browser is the browser tab; see BrowserInput for what agents may do there.
	Browser Feature = "BROWSER"
	// Computer is the Computer tab; see ComputerInput for what agents may do there.
	Computer Feature = "COMPUTER"
	// Relay lets the user's devices use each other. Serving one is not part of it.
	Relay Feature = "RELAY"
)

// Disabled reports whether a feature is turned off.
func Disabled(f Feature) bool {
	switch value(f) {
	case "off", "false", "0", "no", "disabled":
		return true
	}
	return false
}

// BrowserInput reports whether agents may navigate, click and type in the browser
// tab. With WINGMAN_BROWSER=view, or a value that is unknown, they only see it.
func BrowserInput() bool { return enabled(Browser) }

// ComputerInput reports whether agents may click and type in a shared window or
// display. With WINGMAN_COMPUTER=view, or a value that is unknown, they only see it.
func ComputerInput() bool { return enabled(Computer) }

func enabled(f Feature) bool {
	switch value(f) {
	case "", "on", "true", "1", "yes", "enabled":
		return true
	}
	return false
}

func value(f Feature) string {
	return strings.ToLower(strings.TrimSpace(os.Getenv("WINGMAN_" + string(f))))
}
