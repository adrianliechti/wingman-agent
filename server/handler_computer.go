package server

import (
	"context"
	"net/http"
	"time"

	"github.com/adrianliechti/wingman-agent/pkg/harness/tool/browser"
	"github.com/adrianliechti/wingman-agent/pkg/harness/tool/computer"
	"github.com/adrianliechti/wingman-agent/server/ahp"
	"github.com/coder/websocket"
	"github.com/coder/websocket/wsjson"
	"github.com/google/uuid"
)

// ComputerTarget is a single choice in the local picker. Neither the client
// nor the model supplies an OS handle or application identifier.
type ComputerTarget struct {
	Kind         string                                          `json:"kind"` // window or display
	Label        string                                          `json:"label"`
	SystemPicker bool                                            `json:"systemPicker,omitempty"`
	Open         func(context.Context) (computer.Surface, error) `json:"-"`
	Access       func(prompt bool) ComputerAccess                `json:"-"`
	TestControl  func() error                                    `json:"-"`
}

// ComputerAccess is shown only to the sharing client, never sent to the model.
type ComputerAccess struct {
	Panel   string `json:"panel"`
	Bundle  string `json:"bundle,omitempty"`
	App     string `json:"app,omitempty"`
	Control bool   `json:"control"`
	Screen  bool   `json:"screen"`
	Issue   string `json:"issue,omitempty"`
}

// Recheck the OS grant on Start even if the client skipped setup or
// permission changed since the preview. Only Start may move the pointer.
func (t ComputerTarget) blocked(ctx context.Context, a *ComputerAccess) bool {
	if a == nil {
		return false
	}
	if a.Control && t.TestControl != nil && ctx.Err() == nil {
		if err := t.TestControl(); err != nil {
			a.Control = false
			a.Issue = err.Error()
		}
	}
	return !a.Control
}

// The native picker identifies a window only after Open. For a display,
// InputTarget binds the recipient of each batch before we ask for approval.
// All permission checks run serially with input on that same surface.
type computerPermissions interface {
	ControlAccess(prompt bool) ComputerAccess
}

type computerMessage struct {
	Type          string
	URL           string
	Kind          string
	Target        int
	PickID        string
	WindowControl *bool // Refuse older clients that expect separate approval.
	ReviewID      string
	Action        string
}

type computerPrompt struct {
	computer.Update
	PickID string          `json:"pickId,omitempty"`
	Access *ComputerAccess `json:"access,omitempty"`
}

func (s *Server) handleComputer(c *sessionController, w http.ResponseWriter, r *http.Request) {
	if !ahp.OriginAllowed(r) {
		http.Error(w, "origin not allowed", http.StatusForbidden)
		return
	}
	conn, err := websocket.Accept(w, r, &websocket.AcceptOptions{InsecureSkipVerify: true})
	if err != nil {
		return
	}
	defer conn.CloseNow()
	conn.SetReadLimit(16 << 10)
	ctx, cancel := context.WithCancel(r.Context())
	defer cancel()
	write := func(msg any, frame []byte) {
		deadline, stop := context.WithTimeout(ctx, 5*time.Second)
		defer stop()
		if wsjson.Write(deadline, conn, msg) != nil || len(frame) > 0 && conn.Write(deadline, websocket.MessageBinary, frame) != nil {
			cancel()
		}
	}
	fail := func(msg string) {
		write(computer.Update{Status: "error", Error: msg}, nil)
	}
	provider, ok := c.backend.agent.(interface {
		ComputerUse() (computer.Options, bool)
	})
	if !ok {
		fail("This agent does not support Computer Use.")
		return
	}
	opts, enabled := provider.ComputerUse()
	if !enabled {
		fail("Computer Use is disabled.")
		return
	}
	var targets []ComputerTarget
	var notice string
	if s.computerTargets != nil {
		targets, err = s.computerTargets()
		if err != nil {
			notice = err.Error()
		}
	}
	if opts.DisableWeb && len(targets) == 0 {
		fail("No desktop targets available and web access is disabled. " + notice)
		return
	}
	h := c.backend.Project.host
	h.mu.Lock()
	ch := c.chat
	if ch == nil || h.chats[ch.chat.Resource] != ch {
		h.mu.Unlock()
		fail("Computer Use is unavailable for this chat.")
		return
	}
	ch.computerTabs++
	h.mu.Unlock()
	live := &liveTool{cancel: cancel}
	defer func() {
		h.mu.Lock()
		ch.computerTabs--
		if ch.computer == live {
			ch.computer = nil
		}
		h.mu.Unlock()
	}()
	write(map[string]any{"status": "ready", "web": !opts.DisableWeb, "desktop": s.computerTargets != nil, "targets": targets, "notice": notice}, nil)
	var start computerMessage
	for {
		var choice computerMessage
		if err := wsjson.Read(ctx, conn, &choice); err != nil {
			return
		}
		// Never widen a window selection to a display, even on a stale index.
		page := choice.Kind == "web" && choice.Target == 0 && !opts.DisableWeb && choice.URL != ""
		desktop := (choice.Kind == "window" || choice.Kind == "display") &&
			choice.Target > 0 && choice.Target <= len(targets) && choice.URL == "" &&
			targets[choice.Target-1].Kind == choice.Kind
		if desktop && (choice.Type == "check" || choice.Type == "request") {
			var result *ComputerAccess
			if access := targets[choice.Target-1].Access; access != nil {
				a := access(choice.Type == "request")
				result = &a
			}
			write(map[string]any{"status": "access", "selection": choice.Target, "access": result}, nil)
			continue
		}
		valid := choice.Type == "start" && (page || desktop && choice.WindowControl == nil)
		if desktop && targets[choice.Target-1].SystemPicker {
			valid = choice.Type == "pick" && choice.WindowControl == nil
		}
		if !valid {
			fail("Choose one of the available targets.")
			return
		}
		// Reserve the chat before running any active control test.
		h.mu.Lock()
		if h.chats[ch.chat.Resource] != ch || ch.computer != nil {
			h.mu.Unlock()
			fail("Computer Use is unavailable or already active for this chat.")
			return
		}
		ch.computer = live
		h.mu.Unlock()
		if desktop && choice.Type == "start" {
			target := targets[choice.Target-1]
			if target.Access != nil {
				a := target.Access(false)
				if target.blocked(ctx, &a) {
					h.mu.Lock()
					if ch.computer == live {
						ch.computer = nil
					}
					h.mu.Unlock()
					write(map[string]any{"status": "blocked", "selection": choice.Target, "access": a}, nil)
					continue
				}
			}
		}
		start = choice
		break
	}

	// Read during native selection too. Closing the tab cancels a pending
	// picker, preview or review, including while a macOS prompt is open.
	messages := make(chan computerMessage, 8)
	go func() {
		defer cancel()
		for {
			var msg computerMessage
			if err := wsjson.Read(ctx, conn, &msg); err != nil {
				return
			}
			select {
			case messages <- msg:
			default:
				return
			}
		}
	}()
	go func() {
		defer cancel()
		heartbeat := time.NewTicker(20 * time.Second)
		defer heartbeat.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-heartbeat.C:
				deadline, stop := context.WithTimeout(ctx, 5*time.Second)
				err := conn.Ping(deadline)
				stop()
				if err != nil {
					return
				}
			}
		}
	}()
	var surface computer.Surface
	if start.Kind == "web" {
		surface, err = browser.ComputerPage(ctx, start.URL)
	} else {
		surface, err = targets[start.Target-1].Open(ctx)
	}
	if start.Type == "pick" && err == context.Canceled && ctx.Err() == nil {
		write(computer.Update{Status: "cancelled"}, nil)
		return
	}
	if err != nil {
		fail(err.Error())
		return
	}
	ready := make(chan struct{})
	session := computer.New(ctx, surface, func(update computer.Update) {
		<-ready
		write(update, update.Image)
	})
	defer session.Close()
	if native, ok := surface.(interface{ Stopped() <-chan struct{} }); ok {
		go func() {
			select {
			case <-native.Stopped():
				cancel()
			case <-ctx.Done():
			}
		}()
	}
	preview, err := session.Preview()
	if err != nil {
		fail(err.Error())
		return
	}
	access := func(prompt bool) *ComputerAccess {
		if native, ok := surface.(computerPermissions); ok {
			a := native.ControlAccess(prompt)
			return &a
		}
		return nil
	}
	if start.Type == "pick" {
		// A local preview owns a capture, but the chat has no tool yet.
		// Confirmation is valid only for the exact object we just showed.
		pickID := uuid.NewString()
		preview.Status = "selected"
		write(computerPrompt{Update: preview, PickID: pickID, Access: access(false)}, preview.Image)
		for start.Type == "pick" {
			select {
			case <-ctx.Done():
				return
			case msg := <-messages:
				if msg.PickID != pickID || msg.Target != start.Target || msg.Kind != start.Kind || msg.URL != "" {
					fail("The selected target changed. Choose it again.")
					return
				}
				switch msg.Type {
				case "check", "request":
					write(computerPrompt{Update: computer.Update{Status: "access"}, PickID: pickID, Access: access(msg.Type == "request")}, nil)
				case "start":
					if msg.WindowControl != nil {
						fail("Reload Wingman to start sharing.")
						return
					}
					if a := access(false); targets[start.Target-1].blocked(ctx, a) {
						write(computerPrompt{Update: computer.Update{Status: "blocked"}, PickID: pickID, Access: a}, nil)
						continue
					}
					start = msg
				default:
					fail("Confirm the selected target first.")
					return
				}
			}
		}
		// The window may have moved or closed during setup.
		preview, err = session.Preview()
		if err != nil {
			fail(err.Error())
			return
		}
	}

	// Starting a desktop share authorizes input for this surface until
	// disconnect. Only a missing macOS grant can pause a desktop batch.
	// The separate web-page protocol still requires a one-shot review.
	opts.Approve = func(ctx context.Context, review computer.Update) (bool, error) {
		desktop := start.Kind != "web"
		a := access(false)
		if desktop && (a == nil || a.Control) {
			return true, ctx.Err()
		}
		review.ReviewID = uuid.NewString()
		write(computerPrompt{Update: review, Access: a}, nil)
		for {
			select {
			case <-ctx.Done():
				return false, ctx.Err()
			case d := <-messages:
				if d.ReviewID != review.ReviewID {
					continue
				}
				if !desktop {
					return d.Type == "review" && d.Action == "once", ctx.Err()
				}
				if d.Type != "check" && d.Type != "request" {
					continue
				}
				a = access(d.Type == "request")
				if a != nil && a.Control {
					return true, ctx.Err()
				}
				write(computerPrompt{Update: review, Access: a}, nil)
			}
		}
	}
	h.mu.Lock()
	if ctx.Err() == nil && ch.computer == live {
		live.kind = start.Kind
		live.control = session.Tool(opts)
	}
	h.mu.Unlock()
	write(preview, preview.Image)
	close(ready)
	<-ctx.Done()
}
