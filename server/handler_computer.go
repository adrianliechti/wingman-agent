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
}

// ComputerAccess is shown only in the local picker, never sent to the model.
type ComputerAccess struct {
	Panel   string `json:"panel"`
	Bundle  string `json:"bundle,omitempty"`
	App     string `json:"app,omitempty"`
	Control bool   `json:"control"`
	Screen  bool   `json:"screen"`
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
	write(map[string]any{"status": "ready", "web": !opts.DisableWeb, "desktop": s.computerTargets != nil, "targets": targets, "notice": notice}, nil)
	type selection struct {
		Type          string
		URL           string
		Kind          string
		Target        int
		WindowControl bool
	}
	var start selection
	for {
		var choice selection
		if err := wsjson.Read(ctx, conn, &choice); err != nil {
			return
		}
		// Never widen a window selection to a display, even on a stale index.
		page := choice.Kind == "web" && choice.Target == 0 && !opts.DisableWeb && choice.URL != ""
		desktop := (choice.Kind == "window" || choice.Kind == "display") &&
			choice.Target > 0 && choice.Target <= len(targets) && choice.URL == "" &&
			targets[choice.Target-1].Kind == choice.Kind
		if desktop && (choice.Type == "check" || choice.Type == "request") {
			if access := targets[choice.Target-1].Access; access != nil {
				write(map[string]any{"status": "access", "selection": choice.Target, "access": access(choice.Type == "request")}, nil)
			}
			continue
		}
		if choice.Type != "start" || !page && !desktop || choice.WindowControl && choice.Kind != "window" {
			fail("Choose one of the available targets.")
			return
		}
		start = choice
		break
	}
	h := c.backend.Project.host
	live := &liveTool{cancel: cancel}
	h.mu.Lock()
	ch := c.chat
	if ch == nil || h.chats[ch.chat.Resource] != ch || ch.computer != nil {
		h.mu.Unlock()
		fail("Computer Use is unavailable or already active for this chat.")
		return
	}
	ch.computer = live
	h.mu.Unlock()
	defer func() {
		h.mu.Lock()
		if ch.computer == live {
			ch.computer = nil
		}
		h.mu.Unlock()
	}()

	// Only the socket that started this share can answer a pending review.
	// It never accepts coordinates, keystrokes or a replacement target.
	type decision struct {
		Type     string
		ReviewID string
		Action   string
	}
	decisions := make(chan decision, 1)
	go func() {
		defer cancel()
		for {
			var d decision
			if err := wsjson.Read(ctx, conn, &d); err != nil || d.Type != "review" || d.ReviewID == "" {
				return
			}
			select {
			case decisions <- d:
			default:
				return
			}
		}
	}()
	windowControl := start.WindowControl
	opts.Approve = func(ctx context.Context, review computer.Update) (bool, error) {
		if windowControl {
			return true, ctx.Err()
		}
		review.ReviewID = uuid.NewString()
		write(review, nil)
		for {
			select {
			case <-ctx.Done():
				return false, ctx.Err()
			case d := <-decisions:
				if d.ReviewID != review.ReviewID {
					continue
				}
				if d.Action == "window" && start.Kind == "window" {
					windowControl = true
					write(computer.Update{Status: "control", WindowControl: true}, nil)
					return true, ctx.Err()
				}
				return d.Action == "once", ctx.Err()
			}
		}
	}
	var surface computer.Surface
	if start.Kind == "web" {
		surface, err = browser.ComputerPage(ctx, start.URL)
	} else {
		surface, err = targets[start.Target-1].Open(ctx)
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
	h.mu.Lock()
	if ctx.Err() == nil && ch.computer == live {
		live.control = session.Tool(opts)
	}
	h.mu.Unlock()
	preview.WindowControl = start.WindowControl
	write(preview, preview.Image)
	close(ready)
	// Detect a lost network connection even if no close frame arrives.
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
}
