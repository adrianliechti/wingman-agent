package main

import (
	"compress/gzip"
	"io"
	"net/http"
	"net/http/httptest"
	"net/http/httputil"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

const token = "secret-token"

// serve returns a server for the page, and the requests that reach its model
// provider.
func serve(t *testing.T) (*httptest.Server, <-chan *http.Request) {
	t.Helper()
	requests := make(chan *http.Request, 10)
	provider := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests <- r
		_, _ = io.WriteString(w, "reply")
	}))
	t.Cleanup(provider.Close)
	t.Setenv("WINGMAN_URL", provider.URL+"/v1/")
	t.Setenv("WINGMAN_TOKEN", token)
	models, err := modelProxy()
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	for name, content := range map[string]string{"index.html": "page", "agent.wasm": strings.Repeat("wasm", 1000)} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	server := httptest.NewServer(handler(dir, models))
	t.Cleanup(server.Close)
	return server, requests
}

func get(t *testing.T, url string, header map[string]string) (*http.Response, string) {
	t.Helper()
	request, err := http.NewRequestWithContext(t.Context(), http.MethodGet, url, nil)
	if err != nil {
		t.Fatal(err)
	}
	for name, value := range header {
		if name == "Host" {
			request.Host = value
		}
		request.Header.Set(name, value)
	}
	response, err := http.DefaultTransport.RoundTrip(request)
	if err != nil {
		t.Fatal(err)
	}
	defer response.Body.Close()
	body, err := io.ReadAll(response.Body)
	if err != nil {
		t.Fatal(err)
	}
	return response, string(body)
}

func TestModelRequestsGetTheTokenHere(t *testing.T) {
	server, requests := serve(t)
	response, body := get(t, server.URL+"/v1/models", map[string]string{
		"Sec-Fetch-Site": "same-origin", "Authorization": "Bearer -", "Cookie": "a=b", "Origin": server.URL,
	})
	if response.StatusCode != http.StatusOK || body != "reply" {
		t.Fatalf("%s: %q", response.Status, body)
	}
	got := <-requests
	if got.URL.Path != "/v1/models" || got.Header.Get("Authorization") != "Bearer "+token {
		t.Errorf("%s with %q", got.URL.Path, got.Header.Get("Authorization"))
	}
	if got.Header.Get("Cookie") != "" || got.Header.Get("Origin") != "" {
		t.Errorf("headers of the page were passed on: %v", got.Header)
	}
}

func TestOnlyThePageSpendsTheToken(t *testing.T) {
	server, requests := serve(t)
	for name, header := range map[string]map[string]string{
		"another site":    {"Sec-Fetch-Site": "cross-site"},
		"another port":    {"Sec-Fetch-Site": "same-site"},
		"not a page":      {},
		"rebound address": {"Sec-Fetch-Site": "same-origin", "Host": "evil.example:8080"},
	} {
		if response, _ := get(t, server.URL+"/v1/models", header); response.StatusCode != http.StatusForbidden {
			t.Errorf("%s: %s", name, response.Status)
		}
	}
	if len(requests) > 0 {
		t.Error("a request went on to the provider")
	}
}

func TestPageLearnsSettingsButNoSecrets(t *testing.T) {
	for _, name := range []string{"WINGMAN_EFFORT", "WINGMAN_MODEL_COMPLEX", "WINGMAN_MODEL_UTILITY"} {
		t.Setenv(name, "")
	}
	t.Setenv("WINGMAN_MODEL", "a-model")
	server, _ := serve(t)
	_, body := get(t, server.URL+"/config.json", nil)
	if strings.TrimSpace(body) != `{"env":{"WINGMAN_MODEL":"a-model"}}` {
		t.Errorf("config = %s", body)
	}
}

func TestAgentIsCompressed(t *testing.T) {
	server, _ := serve(t)
	response, body := get(t, server.URL+"/agent.wasm", map[string]string{"Accept-Encoding": "gzip"})
	if response.Header.Get("Content-Encoding") != "gzip" || response.Header.Get("Content-Type") != "application/wasm" || len(body) > 1000 {
		t.Fatalf("%v, %d bytes", response.Header, len(body))
	}
	content, err := gzip.NewReader(strings.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	if plain, err := io.ReadAll(content); err != nil || string(plain) != strings.Repeat("wasm", 1000) {
		t.Errorf("content differs: %v", err)
	}
}

func TestModelProxyDefaults(t *testing.T) {
	for _, tc := range []struct{ address, token, wantURL, wantAuth string }{
		{"", "", "http://localhost:4242/v1/models", "Bearer -"},
		{"", token, "http://localhost:4242/v1/models", "Bearer " + token},
		{"https://provider.example/v1", "", "https://provider.example/v1/models", "Bearer -"},
	} {
		t.Setenv("WINGMAN_URL", tc.address)
		t.Setenv("WINGMAN_TOKEN", tc.token)
		models, err := modelProxy()
		if err != nil {
			t.Fatal(err)
		}
		out := httptest.NewRequest(http.MethodGet, "/v1/models", nil)
		models.Rewrite(&httputil.ProxyRequest{Out: out})
		auth := out.Header.Get("Authorization")
		if out.URL.String() != tc.wantURL || auth != tc.wantAuth {
			t.Errorf("got %s with %q, want %s with %q", out.URL, auth, tc.wantURL, tc.wantAuth)
		}
	}
}

func TestModelProxyRequiresHTTPProvider(t *testing.T) {
	for _, address := range []string{"localhost:1234", "relative/v1", "https:///v1", "file:///tmp/provider"} {
		t.Setenv("WINGMAN_URL", address)
		if _, err := modelProxy(); err == nil {
			t.Errorf("accepted provider %q", address)
		}
	}
}
