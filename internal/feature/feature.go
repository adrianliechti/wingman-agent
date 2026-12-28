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
	// Browser is the browser tab; see BrowserUse for what agents may do there.
	Browser Feature = "BROWSER"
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

// BrowserUse reports whether agents may read and control the browser tab. With
// WINGMAN_BROWSER=view only the user can, and so with a value that is unknown.
func BrowserUse() bool {
	switch value(Browser) {
	case "", "on", "true", "1", "yes", "enabled":
		return true
	}
	return false
}

func value(f Feature) string {
	return strings.ToLower(strings.TrimSpace(os.Getenv("WINGMAN_" + string(f))))
}
