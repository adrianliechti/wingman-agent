package server

import (
	"bytes"
	"context"
	"errors"
	"image"
	"image/jpeg"
	"log"
	"math"
	"net/http"
	"net/url"
	"strings"
	"syscall"
	"time"

	"github.com/adrianliechti/scout/agent"
	"github.com/adrianliechti/scout/browser"
	"github.com/adrianliechti/wingman-agent/internal/feature"
	"github.com/adrianliechti/wingman-agent/pkg/harness/tool"
	web "github.com/adrianliechti/wingman-agent/pkg/harness/tool/browser"
	"github.com/adrianliechti/wingman-agent/server/ahp"
	"github.com/coder/websocket"
	"github.com/coder/websocket/wsjson"
)

type browserInput struct {
	Type             string
	URL              string
	Width, Height    int
	Left, Top, Ratio float64
	Covered          bool
	Muted            bool
	Mouse            browser.MouseInit
	Key              browser.KeyInit
	Text             string
}

type browserLocation struct {
	URL       string `json:"url"`
	Title     string `json:"title"`
	Back      bool   `json:"back"`
	Forward   bool   `json:"forward"`
	Loading   bool   `json:"loading"`
	Shared    bool   `json:"shared"`
	Native    bool   `json:"native,omitempty"`
	Error     string `json:"error,omitempty"`
	FailedURL string `json:"failedUrl,omitempty"`
}

func handleBrowser(c *sessionController, w http.ResponseWriter, r *http.Request) {
	if feature.Disabled(feature.Browser) {
		http.Error(w, "the browser is turned off (WINGMAN_BROWSER=off)", http.StatusForbidden)
		return
	}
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
	live := &liveTool{cancel: cancel}
	var controller web.Controller
	var tab *web.Session
	var remote *browserControl
	if r.Context().Value(browserControlKey{}) == true {
		remote = newBrowserControl(ctx, conn)
		controller = remote
	} else {
		tab = web.New(ctx)
		defer tab.Close()
		controller = tab
	}
	if provider, ok := c.backend.agent.(interface {
		BrowserTool(web.Controller) (tool.Tool, bool)
	}); ok {
		if control, enabled := provider.BrowserTool(controller); enabled {
			live.control = control
		}
	} else if c.bridgesHostTools() {
		live.control = controller.Tool(&tool.Elicitation{Confirm: c.backend.Confirm})
		if !feature.BrowserInput() {
			live.control = web.ViewOnly(live.control)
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
			live.cancel()
			ch.browser = nil
		}
		h.mu.Unlock()
	}()

	shared := live.control.Name != ""
	if remote != nil {
		remote.serve(shared)
		return
	}
	serveBrowserView(ctx, conn, tab, shared, BrowserWindow{})
}

// BrowserWindow supplies desktop-only services to the same view and input
// loop used by the web UI. A window without a surface receives JPEG frames.
type BrowserWindow struct {
	web.WindowOptions
	Surface        BrowserSurface
	SetMuted       func(bool)
	ReadClipboard  func() (browser.ClipboardItem, error)
	WriteClipboard func(browser.ClipboardItem) error
}

// BrowserSurface accepts viewport changes even while the page is busy.
// SetBounds and Present can run concurrently. Empty bounds hide the tab.
type BrowserSurface interface {
	SetBounds(image.Rectangle, float64)
	Present(browser.CompositorFrame) error
	Close()
}

// ServeBrowserWindow runs Scout next to the native window. The UI socket
// carries input and location updates. Only the private host socket carries
// tool calls, reviews and results.
func ServeBrowserWindow(ctx context.Context, ui, host *websocket.Conn, window BrowserWindow) {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	host.SetReadLimit(2 * tool.MaxImageResultBytes)
	var shared bool
	if err := wsjson.Read(ctx, host, &shared); err != nil {
		_ = ui.Close(websocket.StatusPolicyViolation, "Browser unavailable or already open for this chat")
		return
	}
	tab := web.NewWindow(ctx, window.WindowOptions)
	defer tab.Close()
	go func() {
		defer cancel()
		serveBrowserCalls(ctx, host, tab)
	}()
	serveBrowserView(ctx, ui, tab, shared, window)
	cancel()
}

func serveBrowserView(ctx context.Context, conn *websocket.Conn, tab *web.Session, shared bool, window BrowserWindow) {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	conn.SetReadLimit(128 << 10)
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
			// A tool may hold the page while waiting on a review. Never
			// leave a native surface over a dialog or a different tab.
			if window.Surface != nil && (input.Type == "resize" || input.Type == "hidden") {
				window.Surface.SetBounds(input.bounds(), input.Ratio)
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

	view := browserView{tab: tab, window: window, width: 1024, height: 720, visible: true}
	defer view.detach()
	fps := 15
	if window.Surface != nil {
		fps = 60
	}
	tick := time.NewTicker(time.Second / time.Duration(fps))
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
		if fps != 15 && view.window.Surface == nil {
			fps = 15
			tick.Reset(time.Second / time.Duration(fps))
		}
		if ctx.Err() != nil {
			return
		}
		loc.Shared = shared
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

func (in browserInput) bounds() image.Rectangle {
	if in.Type != "resize" || in.Covered || in.Width < 1 || in.Width > 8192 || in.Height < 1 || in.Height > 8192 ||
		in.Ratio < 0.25 || in.Ratio > 16 || math.Abs(in.Left) > 32768 || math.Abs(in.Top) > 32768 {
		return image.Rectangle{}
	}
	pixel := func(css float64) int { return int(math.Round(css * in.Ratio)) }
	return image.Rect(pixel(in.Left), pixel(in.Top), pixel(in.Left+float64(in.Width)), pixel(in.Top+float64(in.Height)))
}

type browserView struct {
	window        BrowserWindow
	compositor    *browser.Compositor
	presented     bool
	scale         float64
	preventPaste  bool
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
	v.renderer, v.compositor = nil, nil
	v.preventPaste = false
	if v.window.MediaHost != nil {
		p.SetMediaHost(v.window.MediaHost)
	}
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
		if loc.URL == "about:blank" || loc.URL == "" {
			loc.URL = ""
			if v.presented {
				_ = v.window.Surface.Present(browser.CompositorFrame{Reset: true})
				v.presented = false
				v.compositor = nil
			}
			return nil
		}
		if surface := v.window.Surface; surface != nil && v.scale > 0 {
			if v.compositor == nil {
				v.compositor = p.NewCompositor(nil)
			}
			f, err := v.compositor.Frame(browser.CompositeOptions{Live: true, Scale: v.scale})
			if err == nil {
				err = surface.Present(f)
			}
			if err == nil {
				loc.Native, v.presented = true, true
				v.renderer = nil
				return nil
			}
			log.Printf("Scout: falling back to web frames: %v", err)
			surface.Close()
			v.presented = false
			v.window.Surface = nil
			v.compositor = nil
		}
		if v.renderer == nil {
			v.renderer = p.NewRenderer(nil)
		}
		var err error
		frame, err = v.renderer.Render(browser.RenderOptions{Live: true})
		return err
	})
	return
}

func (v *browserView) input(ctx context.Context, in browserInput) error {
	switch in.Type {
	case "mute":
		if v.window.SetMuted != nil {
			v.window.SetMuted(in.Muted)
		}
		return nil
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
			width, height := min(2560, max(1, in.Width)), min(1600, max(1, in.Height))
			v.scale = 0
			if v.window.Surface != nil && !in.bounds().Empty() {
				width, height = in.Width, in.Height
				v.scale = min(in.Ratio, 4, math.Sqrt(16<<20/float64(width*height)))
			}
			if v.width != width || v.height != height {
				v.width, v.height = width, height
				p.SetViewport(width, height)
			}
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
		case "mousePressed", "mouseReleased", "mouseMoved", "mouseWheel", "keyDown", "keyUp", "paste", "copy", "cut":
			return v.pageInput(p, in)
		default:
			return errors.New("unknown browser input")
		}
		return nil
	})
}

// Clipboard access is confined to the window input path. A tool's key
// presses and the page's asynchronous clipboard API stay inside Scout.
func (v *browserView) pageInput(p *browser.Page, in browserInput) error {
	var item browser.ClipboardItem
	if in.Type == "paste" && v.window.ReadClipboard != nil {
		if v.preventPaste {
			v.preventPaste = false
			return nil
		}
		var err error
		item, err = v.window.ReadClipboard()
		if err != nil {
			return err
		}
	}
	err := p.Do(func(c *browser.Context) {
		if c == nil {
			return
		}
		switch in.Type {
		case "keyDown":
			allowed := c.KeyDown(in.Key)
			key := strings.ToLower(in.Key.Key)
			shortcut := in.Key.Modifiers == 2 || in.Key.Modifiers == 4
			v.preventPaste = !allowed && in.Key.Modifiers&(2|4) != 0 && key == "v"
			if allowed && shortcut && v.window.WriteClipboard != nil {
				switch key {
				case "c":
					item = c.Copy()
				case "x":
					item = c.Cut()
				}
			}
		case "keyUp":
			c.KeyUp(in.Key)
		case "paste":
			if v.window.ReadClipboard != nil {
				c.Paste(item)
			} else {
				c.InsertText(in.Text)
			}
		case "copy", "cut":
			if v.window.WriteClipboard != nil {
				if in.Type == "copy" {
					item = c.Copy()
				} else {
					item = c.Cut()
				}
			}
		default:
			c.MouseEvent(in.Type, in.Mouse)
		}
	})
	if err == nil && item != nil && in.Type != "paste" {
		return v.window.WriteClipboard(item)
	}
	return err
}
