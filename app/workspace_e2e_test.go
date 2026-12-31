//go:build e2e

package main

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"
)

// Exercise the desktop routes and real local shells without a GUI renderer.
// The window falls back to inline frames, as it does behind a menu.
func TestDesktopWorkspaces(t *testing.T) {
	env := desktopTestEnv(t)
	testGateway(t)
	t.Setenv("WINGMAN_MODEL", "test")
	t.Setenv("WINGMAN_RELAY", "off")
	window := httptest.NewServer(newTestApp(newTestHosts(t, hostsThatStay)))
	defer window.Close()
	site := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/more" {
			fmt.Fprint(w, "<!doctype html><title>Details</title>Details")
			return
		}
		fmt.Fprint(w, "<!doctype html><title>Forecast</title><a style='display:block;height:70px' href='/more'>Weather details</a>")
	}))
	defer site.Close()
	args := []string{"playwright", "test", "e2e/workspaces.spec.ts", "--output", t.TempDir()}
	if browser := os.Getenv("E2E_BROWSER"); browser != "" {
		args = append(args, "--browser", browser)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 90*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, "npx", args...)
	cmd.Dir = filepath.Join("..", "server", "ui")
	cmd.Env = append(env, "E2E_BASE_URL="+window.URL, "E2E_LOCAL_SITE="+site.URL)
	if output, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("desktop workspace test: %v\n%s", err, output)
	}
}
