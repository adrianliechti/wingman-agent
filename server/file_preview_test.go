package server

import (
	"io"
	"net"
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

func TestFilePreviewDesignIPv6(t *testing.T) {
	probe, err := net.Listen("tcp6", "[::1]:0")
	if err != nil {
		t.Skip("IPv6 loopback unavailable")
	}
	probe.Close()
	app, _ := newWorkspaceTestApp(t, map[string]string{"home.html": "<p>Hello</p>"})
	jar, _ := cookiejar.New(nil)
	client := &http.Client{Jar: jar, Timeout: 5 * time.Second}
	defer client.CloseIdleConnections()
	res, err := client.Get(app.preview.startURL("home.html", "[::1]:4242", true))
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	body, _ := io.ReadAll(res.Body)
	if res.Request.URL.Hostname() != "::1" || !strings.Contains(string(body), "http://[::1]:4242") {
		t.Fatalf("preview from %s: %s", res.Request.URL.Host, body)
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
	if address.Path != preview.designPath(".")+"home.html" || address.Query().Has("token") {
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

func TestDesignPreviewsKeepTheirOwnAssets(t *testing.T) {
	dir := t.TempDir()
	for _, name := range []string{"first", "second", "plain"} {
		folder := filepath.Join(dir, name)
		if err := os.Mkdir(folder, 0o755); err != nil {
			t.Fatal(err)
		}
		for _, file := range []string{"page.html", "tokens.css"} {
			if err := os.WriteFile(filepath.Join(folder, file), []byte(name), 0o644); err != nil {
				t.Fatal(err)
			}
		}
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
	defer client.CloseIdleConnections()
	get := func(address string) (*url.URL, string) {
		t.Helper()
		res, err := client.Get(address)
		if err != nil {
			t.Fatal(err)
		}
		defer res.Body.Close()
		body, err := io.ReadAll(res.Body)
		if err != nil || res.StatusCode != http.StatusOK {
			t.Fatalf("get %s: %v %s", res.Request.URL.Path, err, res.Status)
		}
		return res.Request.URL, string(body)
	}
	pages := map[string]*url.URL{}
	for _, name := range []string{"first", "plain", "second"} {
		pages[name], _ = get(preview.startURL(name+"/page.html", "127.0.0.1:4242", name != "plain"))
	}
	for name, page := range pages {
		asset, _ := page.Parse("tokens.css")
		if _, got := get(asset.String()); got != name {
			t.Errorf("%s loaded %q tokens", name, got)
		}
	}
}
