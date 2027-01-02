package external

import (
	"os"
	"os/exec"
	"strings"
)

func LookupPath(tool, fallback string) string {
	key := "WINGMAN_" + strings.ToUpper(strings.ReplaceAll(tool, "-", "_")) + "_PATH"

	if v := strings.TrimSpace(os.Getenv(key)); v != "" {
		return v
	}

	return fallback
}

// Find resolves a configured command or CLI name for native agent discovery.
func Find(command string) (string, bool) {
	path, err := exec.LookPath(command)
	return path, err == nil
}
