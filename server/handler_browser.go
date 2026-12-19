package server

import (
	"bytes"
	"context"
	"errors"
	"image/jpeg"
	"net/http"
	"net/url"
	"syscall"
	"time"

	"github.com/adrianliechti/scout/agent"
	"github.com/adrianliechti/scout/browser"
	"github.com/adrianliechti/wingman-agent/pkg/harness/tool"
	web "github.com/adrianliechti/wingman-agent/pkg/harness/tool/browser"
	"github.com/adrianliechti/wingman-agent/server/ahp"
	"github.com/coder/websocket"
	"github.com/coder/websocket/wsjson"
)

// A live browser belongs to the WebSocket that opened it. The chat's pointer
// is protected by host.mu, like the other tools offered at the start of a turn.
type liveBrowser struct {
	tab     *web.Session
	control tool.Tool
	cancel  context.CancelFunc
}

func (a *Chat) closeBrowser() {
	if a.browser != nil {
		a.browser.cancel()
		a.browser = nil
	}
}

type browserInput struct {
	Type          string
	URL           string
	Width, Height int
	Mouse         browser.MouseInit
	Key           browser.KeyInit
	Text          string
}

type browserLocation struct {
	URL       string `json:"url"`
	Title     string `json:"title"`
	Back      bool   `json:"back"`
	Forward   bool   `json:"forward"`
	Loading   bool   `json:"loading"`
	Shared    bool   `json:"shared"`
	Error     string `json:"error,omitempty"`
	FailedURL string `json:"failedUrl,omitempty"`
}

func handleBrowser(c *sessionController, w http.ResponseWriter, r *http.Request) {
	if !ahp.OriginAllowed(r) {
		http.Error(w, "origin not allowed", http.StatusForbidden)
		return
	}
	conn, err := websocket.Accept(w, r, &websocket.AcceptOptions{InsecureSkipVerify: true})
	if err != nil {
		return
	}
	defer conn.CloseNow()
	conn.SetReadLimit(128 << 10)
	ctx, cancel := context.WithCancel(r.Context())
	defer cancel()
	stop := context.AfterFunc(ctx, func() { _ = conn.CloseNow() })
	defer stop()
	live := &liveBrowser{tab: web.New(ctx), cancel: cancel}
	defer live.tab.Close()
	if provider, ok := c.backend.agent.(interface {
		BrowserTool(*web.Session) (tool.Tool, bool)
	}); ok {
		if control, enabled := provider.BrowserTool(live.tab); enabled {
			live.control = control
		}
	}

	h := c.backend.Project.host
	h.mu.Lock()
	ch := c.chat
	if ch == nil || h.chats[ch.chat.Resource] != ch || ch.browser != nil {
		h.mu.Unlock()
		_ = conn.Close(websocket.StatusPolicyViolation, "Browser unavailable or already open for this chat")
		return
	}
	ch.browser = live
	h.mu.Unlock()
	defer func() {
		h.mu.Lock()
		if ch.browser == live {
			ch.closeBrowser()
		}
		h.mu.Unlock()
	}()

	// Keep reading during tool approval and page loads so disconnects cancel
	// the pending action even while the page is busy.
	inputs := make(chan browserInput, 128)
	go func() {
		defer cancel()
		for {
			var input browserInput
			if err := wsjson.Read(ctx, conn, &input); err != nil {
				return
			}
			select {
			case inputs <- input:
			default:
				// Coalesce expendable hover events if a slow page is still loading.
				if input.Type != "mouseMoved" && input.Type != "mouseWheel" {
					return
				}
			}
		}
	}()

	view := browserView{tab: live.tab, width: 1024, height: 720, visible: true}
	defer view.detach()
	tick := time.NewTicker(time.Second / 15)
	defer tick.Stop()
	var last browserLocation
	first := true
	for {
		select {
		case <-ctx.Done():
			return
		case in := <-inputs:
			if err := view.input(ctx, in); err != nil {
				view.failure = navigationFailure{message: err.Error()}
			}
			continue
		case <-tick.C:
		}
		if !view.visible && !first {
			continue
		}
		loc, frame, err := view.render(ctx)
		if ctx.Err() != nil {
			return
		}
		loc.Shared = live.control.Name != ""
		if err != nil {
			loc.Error = err.Error()
		}
		if !first && loc == last && !frame.Changed() {
			continue
		}
		write, cancelWrite := context.WithTimeout(ctx, 10*time.Second)
		if first || loc != last {
			err = wsjson.Write(write, conn, loc)
			last, first = loc, false
		}
		if err == nil && frame.Changed() {
			var buf bytes.Buffer
			err = jpeg.Encode(&buf, frame.Image, &jpeg.Options{Quality: 90})
			if err == nil {
				err = conn.Write(write, websocket.MessageBinary, buf.Bytes())
			}
		}
		cancelWrite()
		if err != nil {
			return
		}
	}
}

type browserView struct {
	tab           *web.Session
	width, height int
	visible       bool
	page          *browser.Page
	renderer      *browser.Renderer
	unsubscribe   func()
	navigation    chan navigationFailure
	failure       navigationFailure
}

type navigationFailure struct {
	url, message string
}

func failedNavigation(e browser.NavigationFailedEvent) navigationFailure {
	var failure navigationFailure
	failure.message = e.Err.Error()
	if u, err := url.Parse(e.URL); err == nil && (u.Scheme == "http" || u.Scheme == "https") && u.User == nil {
		failure.url = u.String()
		if errors.Is(e.Err, syscall.ECONNREFUSED) {
			failure.message = "Connection to " + u.Host + " was refused."
		}
	}
	return failure
}

func (v *browserView) detach() {
	if v.unsubscribe != nil {
		v.unsubscribe()
	}
}

// A link can switch Scout to a popup. Always paint the page the agent sees.
func (v *browserView) watch(p *browser.Page) {
	if v.page == p {
		return
	}
	v.detach()
	v.page = p
	p.SetViewport(v.width, v.height)
	v.renderer = p.NewRenderer(nil)
	v.failure = navigationFailure{}
	events := make(chan navigationFailure, 8)
	v.navigation = events
	v.unsubscribe = p.Subscribe(func(ev browser.Event) {
		var msg navigationFailure
		switch e := ev.(type) {
		case browser.NavigationStartedEvent, browser.NavigatedEvent:
		case browser.NavigationFailedEvent:
			msg = failedNavigation(e)
		default:
			return
		}
		select {
		case events <- msg:
		default:
		}
	})
}

func (v *browserView) render(ctx context.Context) (loc browserLocation, frame browser.RenderFrame, err error) {
	err = v.tab.Use(ctx, func(a *agent.Session) error {
		p := a.Active().Page
		v.watch(p)
		for len(v.navigation) > 0 {
			v.failure = <-v.navigation
		}
		loc.Error, loc.FailedURL = v.failure.message, v.failure.url
		urls, index := p.HistoryEntries()
		loc.Back = index > 0 || len(a.Browser().Pages()) > 1
		loc.Forward = index < len(urls)-1
		if err := p.Do(func(c *browser.Context) {
			if c == nil {
				return
			}
			loc.URL, loc.Title = c.URL().String(), c.Title()
			navigating, loaded, _ := c.LoadState()
			loc.Loading = navigating || !loaded
		}); err != nil {
			return err
		}
		if loc.URL == "about:blank" {
			loc.URL = ""
			return nil
		}
		var err error
		frame, err = v.renderer.Render(browser.RenderOptions{Live: true})
		return err
	})
	return
}

func (v *browserView) input(ctx context.Context, in browserInput) error {
	switch in.Type {
	case "navigate":
		v.failure = navigationFailure{}
		return v.tab.Open(ctx, in.URL)
	case "hidden":
		v.visible = false
		return nil
	}
	return v.tab.Use(ctx, func(a *agent.Session) error {
		p := a.Active().Page
		v.watch(p)
		switch in.Type {
		case "resize":
			v.visible = true
			v.width, v.height = min(2560, max(1, in.Width)), min(1600, max(1, in.Height))
			p.SetViewport(v.width, v.height)
		case "back":
			if _, index := p.HistoryEntries(); index <= 0 && len(a.Browser().Pages()) > 1 {
				return a.CloseTab("")
			}
			p.GoHistory(-1)
		case "forward":
			p.GoHistory(1)
		case "reload":
			// On failure Scout keeps the previous document and history. Retrying
			// a link should revisit the failed target without granting new access.
			if v.failure.url != "" {
				p.StartNavigation(v.failure.url, "", func(string, error) {})
			} else {
				p.Reload(func(string, error) {})
			}
		case "mousePressed", "mouseReleased", "mouseMoved", "mouseWheel", "keyDown", "keyUp", "paste":
			return p.Do(func(c *browser.Context) {
				if c == nil {
					return
				}
				switch in.Type {
				case "keyDown":
					c.KeyDown(in.Key)
				case "keyUp":
					c.KeyUp(in.Key)
				case "paste":
					c.InsertText(in.Text)
				default:
					c.MouseEvent(in.Type, in.Mouse)
				}
			})
		default:
			return errors.New("unknown browser input")
		}
		return nil
	})
}
