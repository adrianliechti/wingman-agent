package server

import (
	"io"
	"net/http"
	"net/http/cookiejar"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

func TestFilePreviewConcurrentClose(t *testing.T) {
	root, err := os.OpenRoot(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = root.Close() })
	preview, err := newFilePreviewServer(root)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(preview.Close)
	client := &http.Client{Timeout: 5 * time.Second}
	defer client.CloseIdleConnections()
	response, err := client.Get(preview.URL())
	if err != nil {
		t.Fatal(err)
	}
	_ = response.Body.Close()

	var closers sync.WaitGroup
	for range 16 {
		closers.Go(preview.Close)
	}
	closers.Wait()
	select {
	case <-preview.done:
	default:
		t.Fatal("Close returned before the preview server stopped")
	}
	if response, err := client.Get(preview.URL()); err == nil {
		_ = response.Body.Close()
		t.Fatal("preview still accepted a connection after Close")
	}
}

func TestFilePreviewDesign(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "home.html"), []byte("<h1>Saved page</h1>"), 0o644); err != nil {
		t.Fatal(err)
	}
	root, err := os.OpenRoot(dir)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = root.Close() })
	preview, err := newFilePreviewServer(root)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(preview.Close)
	jar, _ := cookiejar.New(nil)
	client := &http.Client{Jar: jar, Timeout: 5 * time.Second}
	get := func(target string) (*http.Response, string) {
		t.Helper()
		response, err := client.Get(target)
		if err != nil {
			t.Fatal(err)
		}
		defer response.Body.Close()
		body, _ := io.ReadAll(response.Body)
		return response, string(body)
	}

	response, body := get(preview.startURL("home.html", "127.0.0.1:4242", true))
	address := response.Request.URL
	if !strings.Contains(body, `"http://127.0.0.1:4242"`) || strings.Contains(body, "Saved page") {
		t.Fatalf("loader does not name its canvas: %s", body)
	}
	if address.Path != "/home.html" || address.Query().Has("token") {
		t.Fatalf("loader address = %s", address)
	}
	if _, body := get(preview.startURL("home.html", "127.0.0.1:4242", false)); !strings.Contains(body, "Saved page") {
		t.Fatalf("plain preview = %s", body)
	}

	// The cookie's own signed value must not name an allowed origin.
	for _, design := range []string{"http://127.0.0.1:9999", preview.sign("", "http://127.0.0.1:9999")} {
		address.RawQuery = url.Values{"design": {design}}.Encode()
		if response, _ := get(address.String()); response.StatusCode != http.StatusUnauthorized {
			t.Errorf("design=%s status = %d", design, response.StatusCode)
		}
	}
}
