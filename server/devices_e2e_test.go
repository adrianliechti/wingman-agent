//go:build e2e

package server

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"testing"

	"github.com/adrianliechti/wingman-agent/pkg/device"
)

// Two desktop servers that share only a relay; the browser sits at the office.
func TestWebUIE2EDevices(t *testing.T) {
	if dir := os.Getenv("E2E_STATIC_DIR"); dir != "" {
		previous := StaticFS
		StaticFS = os.DirFS(dir)
		t.Cleanup(func() { StaticFS = previous })
	}
	model := httptest.NewServer(http.HandlerFunc(new(webE2EModel).handler))
	defer model.Close()
	t.Setenv("WINGMAN_URL", model.URL)
	t.Setenv("WINGMAN_MODEL", "gpt-5.4")
	relay := deviceTestRelay(t)
	password := device.NewPassword()

	home := newDeviceSite(t)
	var state devicesResponse
	body, _ := json.Marshal(map[string]string{"relay": relay, "password": password, "name": "home"})
	home.json(t, http.MethodPost, "/api/devices/join", "", string(body), &state)
	folder := canonicalPath(t.TempDir())
	if err := os.Mkdir(filepath.Join(folder, "garden"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(folder, "garden", "tomatoes.md"), []byte("# Water them daily\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	office := newDeviceSite(t)
	cmd := exec.CommandContext(t.Context(), "npx", "playwright", "test", "e2e/devices.spec.ts", "--config", "playwright.config.ts")
	cmd.Dir = "ui"
	cmd.Env = append(os.Environ(),
		"E2E_BASE_URL="+office.web.URL,
		"E2E_SESSION_FOLDER="+testSessionFolder(t),
		"E2E_SESSION_FOLDER_AGAIN="+testSessionFolder(t),
		"E2E_RELAY="+relay,
		"E2E_PASSWORD="+password,
		"E2E_REMOTE_FOLDER="+folder,
	)
	if output, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("playwright: %v\n%s", err, output)
	}
}

func TestWebUIE2ESwitches(t *testing.T) {
	if dir := os.Getenv("E2E_STATIC_DIR"); dir != "" {
		previous := StaticFS
		StaticFS = os.DirFS(dir)
		t.Cleanup(func() { StaticFS = previous })
	}
	model := httptest.NewServer(http.HandlerFunc(new(webE2EModel).handler))
	defer model.Close()
	t.Setenv("WINGMAN_URL", model.URL)
	t.Setenv("WINGMAN_MODEL", "gpt-5.4")
	t.Setenv("WINGMAN_RELAY", "off")
	for _, browser := range []string{"off", "view"} {
		t.Run(browser, func(t *testing.T) {
			t.Setenv("WINGMAN_BROWSER", browser)
			site := newDeviceSite(t)
			cmd := exec.CommandContext(t.Context(), "npx", "playwright", "test", "e2e/switches.spec.ts", "--grep", "browser "+browser, "--config", "playwright.config.ts")
			cmd.Dir = "ui"
			cmd.Env = append(os.Environ(), "E2E_BASE_URL="+site.web.URL, "E2E_SESSION_FOLDER="+testSessionFolder(t))
			if output, err := cmd.CombinedOutput(); err != nil {
				t.Fatalf("playwright: %v\n%s", err, output)
			}
		})
	}
}
