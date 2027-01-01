package main

import (
	"encoding/json"
	"errors"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"time"

	"github.com/google/uuid"
)

// Resolve only an existing local window. A web view never supplies a path
// for Finder or File Explorer, and a device session has no local instance.
func (a *App) localWorkspace(instance string) (string, error) {
	host := a.host.Load()
	if host == nil || uuid.Validate(instance) != nil {
		return "", errors.New("no local workspace selected")
	}
	status, data, err := host.call(http.MethodGet, "/api/workspace?instance="+url.QueryEscape(instance), nil, 5*time.Second)
	if err != nil {
		return "", err
	}
	var window struct {
		Instance string `json:"instanceId"`
		Path     string `json:"path"`
	}
	if status != http.StatusOK || json.Unmarshal(data, &window) != nil ||
		window.Instance != instance || !filepath.IsAbs(window.Path) {
		return "", errors.New("workspace is no longer open")
	}
	if info, err := os.Stat(window.Path); err != nil || !info.IsDir() {
		return "", errors.New("workspace folder is unavailable")
	}
	return window.Path, nil
}

func (a *App) handleRevealWorkspace(w http.ResponseWriter, r *http.Request) {
	path, err := a.localWorkspace(r.Header.Get("X-Wingman-Instance"))
	if err != nil {
		http.Error(w, err.Error(), http.StatusConflict)
		return
	}
	var cmd *exec.Cmd
	switch runtime.GOOS {
	case "darwin":
		cmd = exec.Command("/usr/bin/open", "-R", path)
	case "windows":
		cmd = exec.Command("explorer.exe", "/select,", path)
	default:
		cmd = exec.Command("xdg-open", path)
	}
	if err := cmd.Start(); err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	go func() { _ = cmd.Wait() }()
	w.WriteHeader(http.StatusNoContent)
}
