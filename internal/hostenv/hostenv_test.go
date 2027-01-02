package hostenv

import (
	"path/filepath"
	"testing"
	"time"
)

func TestLocalShellAndTimezoneFromEnvironment(t *testing.T) {
	t.Setenv("SHELL", filepath.Join("opt", "bin", "zsh"))
	t.Setenv("TZ", "Europe/Berlin")

	if got := Shell(); got != "zsh" {
		t.Fatalf("Shell() = %q, want zsh", got)
	}
	if got := Timezone(time.Now()); got != "Europe/Berlin" {
		t.Fatalf("Timezone() = %q, want Europe/Berlin", got)
	}
}
