//go:build !js

package fetch

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"sync/atomic"
	"time"

	"github.com/adrianliechti/scout/agent"
	"github.com/adrianliechti/scout/browser"
	"github.com/adrianliechti/scout/markdown"
	"github.com/adrianliechti/wingman-agent/pkg/harness/tool"
	"github.com/adrianliechti/wingman-agent/pkg/httpclient"
)

// Scout owns the navigation, including the first request, redirects and cookies.
// Its transport checks every hop. Once the document arrives, page scripts can
// only read resources at the final origin, even if other origins were approved.
type pageReader struct {
	ctx       context.Context
	cancel    context.CancelFunc
	approvals *hostApprovals
	user      *url.Userinfo
	view      pageView
	requests  atomic.Int32
	document  atomic.Pointer[response]
}

func navigate(ctx context.Context, u *url.URL, approvals *hostApprovals, view pageView) (tool.Result, error) {
	navCtx, cancel := context.WithCancel(ctx)
	defer cancel()
	reader := &pageReader{ctx: navCtx, cancel: cancel, approvals: approvals, user: u.User, view: view}
	// Keep URL credentials out of the DOM, navigation errors and referrers.
	target := *u
	target.User = nil
	b := browser.New(browser.Options{
		AllowFileURLs: false, ScriptTimeout: time.Second, NavigationTimeout: fetchTimeout,
		Transport: reader,
	})
	defer b.Close()
	s := agent.New(b, agent.Options{WaitUntil: "domcontentloaded", StopScriptsAfterLoad: true})
	defer s.Close()
	tab := s.NewTab()
	_, err := s.Navigate(navCtx, target.String(), false)
	cancel()
	if ctx.Err() != nil {
		return tool.Result{}, ctx.Err()
	}
	doc := reader.document.Load()
	if doc == nil {
		if err == nil {
			err = errors.New("navigation returned no document")
		}
		return tool.Result{}, err
	}
	if err == nil {
		if content, location, err := pageMarkdown(tab.Page); err == nil && content != "" {
			return view.result(ctx, content, map[string]any{"url": location, "media_type": doc.contentType}, false, "")
		}
	}
	// Downloads and incomplete pages never enter the script engine. A failed
	// render can still use the same bounded source for static extraction.
	return doc.result(ctx, view)
}

// URL credentials apply to the document only and stop at the first change
// of origin. Never put them on the request Scout uses for future redirects.
func sameOriginChain(req *http.Request, origin string) bool {
	for req.Response != nil {
		req = req.Response.Request
		previous, err := Origin(req.URL)
		if err != nil || previous != origin {
			return false
		}
	}
	return true
}

func (p *pageReader) RoundTrip(req *http.Request) (*http.Response, error) {
	if err := p.ctx.Err(); err != nil {
		return nil, err
	}
	origin, err := Origin(req.URL)
	if err != nil {
		return nil, err
	}
	if req.URL.User != nil || (req.Method != http.MethodGet && req.Method != http.MethodHead) || req.Header.Get("Upgrade") != "" || req.Body != nil {
		return nil, errors.New("fetch only loads read-only resources")
	}
	doc := p.document.Load()
	n := p.requests.Add(1)
	if doc == nil {
		if n > maxRedirects {
			return nil, fmt.Errorf("stopped after %d redirects", maxRedirects)
		}
		if p.approvals != nil && !p.approvals.allowed(origin) {
			return nil, fmt.Errorf("redirect to unapproved origin %s (%s); fetch that URL directly to approve it", origin, req.URL.Redacted())
		}
	} else {
		if origin != doc.origin {
			return nil, errors.New("fetch only loads same-origin resources")
		}
		if n > 32 {
			return nil, errors.New("too many page resources")
		}
	}

	ctx, cancel := context.WithCancel(req.Context())
	defer cancel()
	stop := context.AfterFunc(p.ctx, cancel)
	defer stop()
	request := req.Clone(ctx)
	if doc == nil && p.user != nil && sameOriginChain(req, origin) {
		password, _ := p.user.Password()
		request.SetBasicAuth(p.user.Username(), password)
	}
	resp, err := httpclient.BrowserTransport().RoundTrip(request)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if doc != nil {
		body, err := io.ReadAll(io.LimitReader(resp.Body, maxReadBytes+1))
		if err != nil {
			return nil, err
		}
		if len(body) > maxReadBytes {
			return nil, errors.New("page resource too large")
		}
		resp.Body = io.NopCloser(bytes.NewReader(body))
		return resp, nil
	}

	switch resp.StatusCode {
	case http.StatusMovedPermanently, http.StatusFound, http.StatusSeeOther, http.StatusTemporaryRedirect, http.StatusPermanentRedirect:
		if resp.Header.Get("Location") != "" {
			resp.Body = http.NoBody
			return resp, nil
		}
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 || resp.StatusCode == http.StatusPartialContent {
		return nil, fmt.Errorf("HTTP %d %s", resp.StatusCode, http.StatusText(resp.StatusCode))
	}
	doc, err = readResponse(ctx, resp, p.view)
	if err != nil {
		return nil, err
	}
	doc.origin = origin
	p.requests.Store(0)
	p.document.Store(doc)
	if !doc.renderable() {
		return nil, errors.New("handled as a download")
	}

	// The source limit applies before script execution. Pass the complete
	// response through with its original headers, including Set-Cookie.
	resp.Body = io.NopCloser(bytes.NewReader(doc.body))
	if !isHTML(doc.contentType, nil) {
		// isHTML also recognizes HTML served as plain text.
		contentType := "text/html"
		if _, params, ok := strings.Cut(doc.contentType, ";"); ok {
			contentType += ";" + params
		}
		resp.Header.Set("Content-Type", contentType)
	}
	timer := time.AfterFunc(5*time.Second, p.cancel)
	context.AfterFunc(p.ctx, func() { timer.Stop() })
	return resp, nil
}

// ReadPage reads the current DOM without navigating or running the page again.
func ReadPage(ctx context.Context, page *browser.Page, args map[string]any) (tool.Result, error) {
	view, err := parsePageView(args)
	if err != nil {
		return tool.Result{}, err
	}
	content, location, err := pageMarkdown(page)
	if err != nil {
		return tool.Result{}, err
	}
	return view.result(ctx, content, map[string]any{"url": location}, false, "")
}

func pageMarkdown(page *browser.Page) (content, location string, err error) {
	err = page.Do(func(c *browser.Context) {
		if c == nil {
			return
		}
		location = c.URL().Redacted()
		content = strings.TrimSpace(markdown.Convert(c, nil, markdown.Options{Links: true, Images: true}))
		if title := strings.TrimSpace(c.Title()); title != "" && !strings.HasPrefix(content, "# "+title+"\n") && content != "# "+title {
			content = "# " + title + "\n\n" + content
		}
	})
	return content, location, err
}
