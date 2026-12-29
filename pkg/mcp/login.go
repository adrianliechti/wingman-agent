package mcp

import (
	"context"
	"net/http"
	"net/url"
	"strings"

	"github.com/modelcontextprotocol/go-sdk/auth"
	"github.com/modelcontextprotocol/go-sdk/oauthex"
	"golang.org/x/oauth2"
)

// LoginRequirement is what a client needs to obtain a token for a server that
// asked for a login.
type LoginRequirement struct {
	Resource oauthex.ProtectedResourceMetadata
	Scopes   []string

	// ClientID is the OAuth client configured for the server, if any.
	ClientID string

	// Expired tells a refused token from a missing one.
	Expired bool
}

// LoginRequirement reports what a server in StateLoginRequired asked for, or
// nil when its challenge is unknown.
func (m *Manager) LoginRequirement(name string) *LoginRequirement {
	m.mu.RLock()
	defer m.mu.RUnlock()
	requirement, ok := m.logins[name]
	if !ok {
		return nil
	}
	if oauth := m.Servers[name].OAuth; oauth != nil {
		requirement.ClientID = oauth.ClientID
	}
	return &requirement
}

// SetToken gives a server an access token that a client obtained. It lasts for
// the manager's lifetime and applies to the next Connect.
func (m *Manager) SetToken(name string, token *oauth2.Token) {
	m.mu.Lock()
	m.tokens[name] = token
	m.mu.Unlock()
}

// loginRecorder keeps the challenge a server answered with, which the OAuth
// handler does not pass on.
type loginRecorder struct {
	auth.OAuthHandler
	manager *Manager
	name    string
	server  ServerConfig
	token   *oauth2.Token // the client-provided one in use, if any
}

func (r *loginRecorder) Authorize(ctx context.Context, req *http.Request, resp *http.Response) error {
	var requirement LoginRequirement
	var metadata string
	challenges, _ := oauthex.ParseWWWAuthenticate(resp.Header.Values("WWW-Authenticate"))
	for _, challenge := range challenges {
		if !strings.EqualFold(challenge.Scheme, "Bearer") {
			continue
		}
		if value := challenge.Params["resource_metadata"]; value != "" {
			metadata = value
		}
		requirement.Scopes = strings.Fields(challenge.Params["scope"])
	}
	requirement.Expired = req.Header.Get("Authorization") != ""

	err := r.OAuthHandler.Authorize(ctx, req, resp)
	if err != nil {
		requirement.Resource = protectedResource(ctx, metadata, r.server.URL)
		r.manager.mu.Lock()
		r.manager.logins[r.name] = requirement
		// A refused token must not shadow a later login.
		if r.token != nil && r.manager.tokens[r.name] == r.token {
			delete(r.manager.tokens, r.name)
		}
		r.manager.mu.Unlock()
	}
	return err
}

// protectedResource reads the metadata a challenge points at, or else that at
// the well-known locations. A server without any is named by its endpoint.
func protectedResource(ctx context.Context, metadata, endpoint string) oauthex.ProtectedResourceMetadata {
	fallback := oauthex.ProtectedResourceMetadata{Resource: redactURL(endpoint)}
	u, err := url.Parse(endpoint)
	if err != nil {
		return fallback
	}
	u.User, u.RawQuery, u.Fragment = nil, "", ""
	fallback.Resource = u.String()
	origin := u.Scheme + "://" + u.Host
	const wellKnown = "/.well-known/oauth-protected-resource"
	for _, candidate := range [][2]string{
		{metadata, fallback.Resource},
		{metadata, origin},
		{origin + wellKnown + strings.TrimSuffix(u.Path, "/"), fallback.Resource},
		{origin + wellKnown, origin},
	} {
		if candidate[0] == "" {
			continue
		}
		if prm, err := oauthex.GetProtectedResourceMetadata(ctx, candidate[0], candidate[1], http.DefaultClient); err == nil && prm != nil {
			return *prm
		}
	}
	return fallback
}
