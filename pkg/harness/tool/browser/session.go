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
	"golang.org/x/net/publicsuffix"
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
	return NewWindow(ctx, WindowOptions{})
}

// WindowOptions supplies the optional native facilities of a desktop tab.
// All tabs use the same transport, origin checks and script limits.
type WindowOptions struct {
	FilePicker browser.FilePicker
	Download   func(context.Context, browser.Download) error
	Video      *browser.VideoPlayer
	Audio      *browser.AudioPlayer
	MediaHost  browser.MediaHost
}

func NewWindow(ctx context.Context, opts WindowOptions) *Session {
	ctx, cancel := context.WithCancel(ctx)
	s := &Session{ctx: ctx, cancel: cancel, gate: make(chan struct{}, 1), allowed: make(map[string]bool)}
	b := browser.New(browser.Options{
		// Renderer fetches visible images itself. Loading every img in the
		// parser as well can duplicate downloads on image-heavy sites.
		Transport: s, AllowFileURLs: false, ScriptTimeout: 3 * time.Second,
		ViewportWidth: 1024, ViewportHeight: 720,
		FilePicker: opts.FilePicker, Download: opts.Download, Video: opts.Video, Audio: opts.Audio,
	})
	s.scout = agent.New(b, agent.Options{WaitUntil: "domcontentloaded"})
	s.scout.NewTab().Page.SetMediaHost(opts.MediaHost)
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

// A top-level visit can be redirected between a site's bare and www
// addresses, or upgraded to HTTPS. Only follow actual document redirects,
// never requests made by a script or an embedded resource. Check the
// registrable domain so a public suffix cannot grant access to a tenant.
func (s *Session) siteRedirect(req *http.Request) bool {
	if req.Response == nil || req.Response.Request == nil || req.Method != http.MethodGet ||
		req.Header.Get("Sec-Fetch-Dest") != "document" || req.Header.Get("Sec-Fetch-Site") != "none" ||
		req.URL.Scheme != "https" || (req.URL.Port() != "" && req.URL.Port() != "443") {
		return false
	}
	from := req.Response.Request.URL
	previous, err := origin(from)
	if err != nil || !s.approved(previous) {
		return false
	}
	if port := from.Port(); port != "" && !(from.Scheme == "https" && port == "443" || from.Scheme == "http" && port == "80") {
		return false
	}
	src, dst := strings.ToLower(from.Hostname()), strings.ToLower(req.URL.Hostname())
	if src == dst {
		return true
	}
	site, err := publicsuffix.EffectiveTLDPlusOne(src)
	return err == nil && (src == site && dst == "www."+site || src == "www."+site && dst == site)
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
		if !s.siteRedirect(req) {
			return nil, fmt.Errorf("blocked %s; navigate to that origin directly to allow it", key)
		}
		s.allow(key)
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
