package server

import (
	"context"
	"errors"
	"net/http"
	"time"

	"github.com/adrianliechti/wingman-agent/internal/feature"
	"github.com/adrianliechti/wingman-agent/pkg/harness"
	"github.com/adrianliechti/wingman-agent/pkg/harness/tool"
	"github.com/adrianliechti/wingman-agent/pkg/harness/tool/computer"
	"github.com/adrianliechti/wingman-agent/server/ahp"
	"github.com/coder/websocket"
	"github.com/coder/websocket/wsjson"
)

// DesktopSurface is the window or display the user chose. Neither the client nor the model supplies an OS handle or
// application identifier.
type DesktopSurface interface {
	computer.Surface
	Kind() string // window or display
	// ControlAccess reports whether the system allows input. With prompt it may
	// show the system's own permission dialog.
	ControlAccess(prompt bool) ComputerAccess
}

// ComputerAccess is shown only to the sharing client, never sent to the model.
type ComputerAccess struct {
	Panel   string `json:"panel"`
	App     string `json:"app,omitempty"`
	Control bool   `json:"control"`
	Screen  bool   `json:"screen,omitempty"` // seeing the screen is not allowed yet
}

// ScreenAccessError names the system setting that lets Wingman see the screen.
type ScreenAccessError struct{ Panel string }

func (e *ScreenAccessError) Error() string { return "allow access in " + e.Panel }

// DesktopSource is a window or display to choose in the Computer tab. The
// client only sends back its position in the list.
type DesktopSource struct {
	Kind   string                                        `json:"kind"` // window or display
	Title  string                                        `json:"title"`
	Detail string                                        `json:"detail,omitempty"`
	Image  []byte                                        `json:"image,omitempty"` // JPEG
	Open   func(context.Context) (DesktopSurface, error) `json:"-"`
}

type computerMessage struct {
	Type   string
	Source *int
}

type computerPrompt struct {
	computer.Update
	Kind    string          `json:"kind,omitempty"`
	Access  *ComputerAccess `json:"access,omitempty"`
	Sources []DesktopSource `json:"sources,omitempty"`
	// ViewOnly tells the tab that the agent will see the target but not control it.
	ViewOnly bool `json:"viewOnly,omitempty"`
}

func (s *Server) handleComputer(c *sessionController, w http.ResponseWriter, r *http.Request) {
	if feature.Disabled(feature.Computer) {
		http.Error(w, "Computer Use is turned off (WINGMAN_COMPUTER=off)", http.StatusForbidden)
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
		write(computer.Update{Status: "error", Call: computer.Call{Error: msg}}, nil)
	}
	var opts computer.Options
	if provider, ok := c.backend.agent.(interface {
		ComputerUse() (computer.Options, bool)
	}); ok {
		var enabled bool
		opts, enabled = provider.ComputerUse()
		if !enabled {
			fail("Computer Use is disabled.")
			return
		}
	} else if c.bridgesHostTools() {
		opts = computer.Options{Function: true, ViewOnly: !feature.ComputerInput()}
	} else {
		fail("This agent does not support Computer Use.")
		return
	}
	if !s.sharesComputer() {
		fail("Open the Wingman Agent app on macOS or Windows to share a window or display.")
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
	live := &liveTool{cancel: cancel, viewOnly: opts.ViewOnly}
	defer func() {
		h.mu.Lock()
		ch.computerTabs--
		if ch.computer == live {
			ch.computer = nil
		}
		h.mu.Unlock()
	}()
	write(computerPrompt{Update: computer.Update{Status: "ready"}, ViewOnly: opts.ViewOnly}, nil)
	var start computerMessage
	if err := wsjson.Read(ctx, conn, &start); err != nil {
		return
	}
	if start.Type != "pick" {
		fail("Choose a window or display to share.")
		return
	}
	h.mu.Lock()
	if h.chats[ch.chat.Resource] != ch || ch.computer != nil {
		h.mu.Unlock()
		fail("Computer Use is unavailable or already active for this chat.")
		return
	}
	ch.computer = live
	h.mu.Unlock()

	// Read during native selection too. Closing the tab cancels a pending
	// picker or permission check.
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
	picked, err := s.pickComputer(ctx, messages, func(msg computerPrompt) { write(msg, nil) })
	if err == context.Canceled && ctx.Err() == nil {
		write(computer.Update{Status: "cancelled"}, nil)
		return
	}
	if err != nil {
		fail(err.Error())
		return
	}
	ready := make(chan struct{})
	session := computer.New(ctx, picked, func(update computer.Update) {
		<-ready
		write(update, update.Image)
	})
	defer session.Close()
	if native, ok := picked.(interface{ Stopped() <-chan struct{} }); ok {
		go func() {
			select {
			case <-native.Stopped():
				cancel()
			case <-ctx.Done():
			}
		}()
	}
	// The chat gets no tool until macOS allows input. The first check may
	// show the system prompt; later checks come from the client. Only looking
	// needs no such permission.
	view, err := picked.View()
	if err != nil {
		fail(err.Error())
		return
	}
	for prompt := true; !opts.ViewOnly; prompt = false {
		a := picked.ControlAccess(prompt)
		if a.Control {
			break
		}
		write(computerPrompt{Update: computer.Update{Status: "blocked", Call: computer.Call{Target: view.Target}}, Kind: picked.Kind(), Access: &a}, nil)
		select {
		case <-ctx.Done():
			return
		case <-messages:
		}
	}
	preview, err := session.Preview()
	if err != nil {
		fail(err.Error())
		return
	}
	// Picking the target approved input until the tab closes. If macOS
	// later blocks an app, the input itself fails with the reason.
	opts.Approve = func(ctx context.Context, _ computer.Update) (bool, error) {
		return true, ctx.Err()
	}
	h.mu.Lock()
	if ctx.Err() == nil && ch.computer == live {
		live.kind = picked.Kind()
		live.control = session.Tool(opts)
	}
	h.mu.Unlock()
	write(computerPrompt{Update: preview, Kind: picked.Kind()}, preview.Image)
	close(ready)
	<-ctx.Done()
}

func (s *Server) pickComputer(ctx context.Context, messages <-chan computerMessage, write func(computerPrompt)) (DesktopSurface, error) {
	if s.computerSources == nil {
		return s.computerPicker(ctx)
	}
	for prompt := true; ; prompt = false {
		sources, err := s.computerSources(ctx, prompt)
		var denied *ScreenAccessError
		if errors.As(err, &denied) {
			access := &ComputerAccess{Panel: denied.Panel, Screen: true}
			write(computerPrompt{Update: computer.Update{Status: "blocked"}, Access: access})
		} else if err != nil {
			return nil, err
		} else {
			write(computerPrompt{Update: computer.Update{Status: "choose"}, Sources: sources})
		}
		for check := false; !check; {
			select {
			case <-ctx.Done():
				return nil, ctx.Err()
			case msg := <-messages:
				switch {
				case msg.Type == "choose" && msg.Source != nil && *msg.Source >= 0 && *msg.Source < len(sources):
					return sources[*msg.Source].Open(ctx)
				case msg.Type == "system" && denied != nil && s.computerPicker != nil:
					return s.computerPicker(ctx)
				case msg.Type == "check" && denied != nil:
					check = true
				}
			}
		}
	}
}

func (s *Server) sharesComputer() bool {
	return !feature.Disabled(feature.Computer) && (s.computerPicker != nil || s.computerSources != nil)
}

type savedComputerCall struct {
	computer.Call
	Screenshot bool `json:"screenshot,omitempty"`
}

// handleComputerHistory reads the session's own tool results, so the history
// lives and is deleted with the session.
func handleComputerHistory(c *sessionController, w http.ResponseWriter, r *http.Request) {
	provider, ok := c.backend.agent.(interface {
		ComputerCalls(sessionID string) []harness.ToolResult
	})
	var results []harness.ToolResult
	if ok {
		results = provider.ComputerCalls(c.ref.SessionID)
	}
	id := r.PathValue("callID")
	calls := []savedComputerCall{}
	for _, result := range results {
		call, ok := computer.SavedCall(result.Metadata)
		if !ok {
			continue
		}
		var shot *tool.ImageContent
		for _, block := range result.Content {
			if block.Image != nil {
				shot = block.Image
			}
		}
		if id == "" {
			calls = append(calls, savedComputerCall{Call: call, Screenshot: shot != nil})
		} else if call.ID == id && shot != nil {
			w.Header().Set("Content-Type", shot.MIMEType)
			w.Header().Set("X-Content-Type-Options", "nosniff")
			w.Header().Set("Cache-Control", "private, max-age=86400, immutable")
			_, _ = w.Write(shot.Data)
			return
		}
	}
	if id != "" {
		http.Error(w, "screenshot not found", http.StatusNotFound)
		return
	}
	writeJSON(w, calls)
}
