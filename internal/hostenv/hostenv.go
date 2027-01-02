// Package hostenv supplies native defaults at the boundary between the
// operating system and a workspace. Virtual filesystems have no host process.
package hostenv

import (
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	"github.com/adrianliechti/wingman-agent/pkg/vfs"
)

// CanExecute reports whether a service can run an operating system process
// in this filesystem. In a browser even the Go host filesystem is virtual.
func CanExecute(fsys vfs.System) bool {
	return vfs.IsHost(fsys) && runtime.GOOS != "js" && runtime.GOOS != "wasip1"
}

func Diagnostics(fsys vfs.System) io.Writer {
	if vfs.IsHost(fsys) {
		return os.Stderr
	}
	return io.Discard
}

// ExpandAllowed substitutes only explicitly permitted environment variables.
// A nil allowlist expands every variable to an empty string.
func ExpandAllowed(value string, allowed map[string]bool) string {
	return os.Expand(value, func(name string) string {
		if allowed[name] {
			return os.Getenv(name)
		}
		return ""
	})
}

func Shell() string {
	for _, name := range []string{"SHELL", "COMSPEC"} {
		if shell := strings.TrimSpace(os.Getenv(name)); shell != "" {
			return filepath.Base(shell)
		}
	}
	return ""
}

func Timezone(now time.Time) string {
	if timezone := strings.TrimPrefix(strings.TrimSpace(os.Getenv("TZ")), ":"); timezone != "" && !filepath.IsAbs(timezone) {
		return timezone
	}
	if timezone := now.Location().String(); timezone != "" && timezone != "Local" {
		return timezone
	}
	if target, err := filepath.EvalSymlinks("/etc/localtime"); err == nil {
		const marker = "/zoneinfo/"
		normalized := filepath.ToSlash(target)
		if index := strings.LastIndex(normalized, marker); index >= 0 {
			return normalized[index+len(marker):]
		}
	}

	name, offset := now.Zone()
	sign := "+"
	if offset < 0 {
		sign = "-"
		offset = -offset
	}
	return fmt.Sprintf("%s (UTC%s%02d:%02d)", name, sign, offset/3600, offset%3600/60)
}
