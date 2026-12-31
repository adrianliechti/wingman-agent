package theme

import (
	"os"
	"strings"

	"github.com/adrianliechti/go-cli/tty"
)

func isLightBackground() bool {
	switch strings.ToLower(strings.TrimSpace(os.Getenv("WINGMAN_THEME"))) {
	case "light":
		return true
	case "dark":
		return false
	}
	return tty.IsLight(os.Stdin, os.Stdout)
}
