package provider

import (
	"net/http"
	"net/url"
	"time"

	"github.com/adrianliechti/wingman-agent/pkg/httpclient"

	"github.com/openai/openai-go/v4"
	"github.com/openai/openai-go/v4/option"
)

// NewOpenAIClient connects to a configured OpenAI-compatible endpoint.
func NewOpenAIClient(baseURL, token string, opts ...option.RequestOption) openai.Client {
	options := []option.RequestOption{option.WithBaseURL(baseURL)}
	endpoint, _ := url.Parse(baseURL)
	if token == "" || endpoint == nil || endpoint.Scheme != "http" || endpoint.Host == "" {
		options = append(options, option.WithAPIKey(token))
		return openai.NewClient(append(options, opts...)...)
	}

	// The SDK's bearer auth requires HTTPS. An explicit HTTP endpoint
	// gets its token from the transport, scoped to the configured origin.
	transport := http.DefaultTransport
	if standard, ok := transport.(*http.Transport); ok {
		standard = standard.Clone()
		standard.ResponseHeaderTimeout = 10 * time.Minute // Match the SDK's default.
		transport = standard
	}
	client, err := httpclient.WithOriginHeaders(&http.Client{Transport: transport}, baseURL, map[string]string{
		"Authorization": "Bearer " + token,
	})
	if err == nil {
		options = append(options, option.WithAPIKey(""), option.WithHeaderDel("Authorization"), option.WithHTTPClient(client))
	} else {
		options = append(options, option.WithAPIKey(token))
	}
	return openai.NewClient(append(options, opts...)...)
}
