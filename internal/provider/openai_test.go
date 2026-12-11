package provider

import (
	"io"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/openai/openai-go/v4/option"
)

func TestNewOpenAIClientScopesHTTPTokenToConfiguredOrigin(t *testing.T) {
	t.Setenv("OPENAI_API_KEY", "inherited")
	t.Setenv("OPENAI_CUSTOM_HEADERS", "Authorization: Bearer inherited")

	newServer := func(wantAuth string) *httptest.Server {
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Path != "/v1/models" || r.Header.Get("Authorization") != wantAuth {
				t.Errorf("request path = %q, Authorization = %q, want /v1/models and %q", r.URL.Path, r.Header.Get("Authorization"), wantAuth)
			}
			w.Header().Set("Content-Type", "application/json")
			io.WriteString(w, `{"object":"list","data":[]}`)
		}))
		t.Cleanup(server.Close)
		return server
	}

	gateway := newServer("Bearer test")
	other := newServer("")
	client := NewOpenAIClient(gateway.URL+"/v1", "test", option.WithMaxRetries(0))
	if _, err := client.Models.List(t.Context()); err != nil {
		t.Fatal(err)
	}
	if _, err := client.Models.List(t.Context(), option.WithBaseURL(other.URL+"/v1")); err != nil {
		t.Fatal(err)
	}
}
