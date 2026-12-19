// Package browser shares one live Scout session between a web tab and its agent.
package browser

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"

	"github.com/adrianliechti/scout/agent"
	"github.com/adrianliechti/scout/browser"
	"github.com/adrianliechti/wingman-agent/pkg/harness/tool/fetch"
	"github.com/adrianliechti/wingman-agent/pkg/httpclient"
)

type Session struct {
	ctx     context.Context
	cancel  context.CancelFunc
	scout   *agent.Session
	gate    chan struct{}
	mu      sync.Mutex
	allowed map[string]bool
}

func New(ctx context.Context) *Session {
	ctx, cancel := context.WithCancel(ctx)
	s := &Session{ctx: ctx, cancel: cancel, gate: make(chan struct{}, 1), allowed: make(map[string]bool)}
	b := browser.New(browser.Options{
		// Renderer fetches visible images itself. Loading every img in the
		// parser as well can duplicate downloads on image-heavy sites.
		Transport: s, AllowFileURLs: false, ScriptTimeout: 3 * time.Second,
		ViewportWidth: 1024, ViewportHeight: 720,
	})
	s.scout = agent.New(b, agent.Options{WaitUntil: "domcontentloaded"})
	s.scout.NewTab()
	return s
}

func (s *Session) Close() {
	s.cancel()
	s.gate <- struct{}{}
	defer func() { <-s.gate }()
	s.scout.Close()
	s.scout.Browser().Close()
}

// Use orders input with model actions. A pinned tool belongs to this particular
// connection, even if the user has since opened another tab for the same chat.
func (s *Session) Use(ctx context.Context, fn func(*agent.Session) error) error {
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-s.ctx.Done():
		return errors.New("browser tab closed")
	case s.gate <- struct{}{}:
	}
	defer func() { <-s.gate }()
	if s.ctx.Err() != nil {
		return errors.New("browser tab closed")
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	return fn(s.scout)
}

func origin(u *url.URL) (string, error) {
	if u.User != nil {
		return "", errors.New("browser URLs cannot contain credentials")
	}
	return fetch.Origin(u)
}

func parseURL(raw string) (*url.URL, string, error) {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil {
		return nil, "", errors.New("invalid browser URL")
	}
	key, err := origin(u)
	return u, key, err
}

// Open is an explicit visit from the address bar. The agent instead requests
// permission through the tool before adding a new origin.
func (s *Session) Open(ctx context.Context, raw string) error {
	u, key, err := parseURL(raw)
	if err != nil {
		return err
	}
	return s.Use(ctx, func(a *agent.Session) error {
		s.allow(key)
		a.Active().Page.StartNavigation(u.String(), "", func(string, error) {})
		return nil
	})
}

func (s *Session) allow(key string) {
	s.mu.Lock()
	s.allowed[key] = true
	s.mu.Unlock()
}

func (s *Session) approved(key string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.allowed[key]
}

// Scout installs its own redirect handler. Enforce the allowlist here for every
// hop, including scripts, frames, popups and WebSocket handshakes.
func (s *Session) RoundTrip(req *http.Request) (*http.Response, error) {
	if err := s.ctx.Err(); err != nil {
		return nil, err
	}
	key, err := origin(req.URL)
	if err != nil {
		return nil, err
	}
	if !s.approved(key) {
		return nil, fmt.Errorf("blocked %s; navigate to that origin directly to allow it", key)
	}
	ctx, cancel := context.WithCancel(req.Context())
	stop := context.AfterFunc(s.ctx, cancel)
	done := func() { stop(); cancel() }
	resp, err := httpclient.BrowserTransport().RoundTrip(req.WithContext(ctx))
	if err != nil {
		done()
		return nil, err
	}
	// HTTP upgrades must keep their writable body.
	body := &responseBody{ReadCloser: resp.Body, done: done}
	if w, ok := resp.Body.(io.Writer); ok {
		resp.Body = struct {
			io.ReadCloser
			io.Writer
		}{body, w}
	} else {
		resp.Body = body
	}
	return resp, nil
}

type responseBody struct {
	io.ReadCloser
	done func()
}

func (b *responseBody) Close() error {
	defer b.done()
	return b.ReadCloser.Close()
}
