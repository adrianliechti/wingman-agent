package server

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"

	"github.com/adrianliechti/wingman-agent/pkg/code"
	"github.com/adrianliechti/wingman-agent/pkg/harness"
	"github.com/adrianliechti/wingman-agent/pkg/harness/tool"
)

func (s *backendRuntime) buildInput(sessionID string, msg Command) ([]harness.Content, error) {
	var input []harness.Content
	if msg.Text != "" {
		input = append(input, harness.Content{Text: msg.Text})
		if !code.IsAgentCommand(s.agent, sessionID, msg.Text) {
			expand := s.Project.workspace.ExpandSkills
			if msg.tui {
				expand = s.Project.workspace.ExpandTerminalSkills
			}
			expanded, changed, err := expand(msg.Text, input)
			if changed {
				s.Project.workspaceChanged(Frame{Type: EvtSkillsChanged})
			}
			if err != nil {
				return nil, err
			}
			input = expanded
		}
	}
	var rootPath string
	if s.Project.workspace != nil {
		rootPath = s.Project.workspace.RootPath
	}
	for _, f := range msg.Files {
		input = append(input, harness.Content{Text: fmt.Sprintf("[File: %s]", f)})
		if dataURL := readAttachedWorkspaceImage(f, rootPath); dataURL != "" {
			input = append(input, harness.Content{File: &harness.File{Name: f, Data: dataURL}})
		}
	}
	for _, img := range msg.Images {
		if img == "" {
			continue
		}
		input = append(input, harness.Content{File: &harness.File{Data: img}})
	}
	return input, nil
}

func readAttachedWorkspaceImage(path, rootPath string) string {
	resolved := path
	if !filepath.IsAbs(resolved) {
		if rootPath == "" {
			return ""
		}
		resolved = filepath.Join(rootPath, resolved)
	}
	f, err := os.Open(filepath.Clean(resolved))
	if err != nil {
		return ""
	}
	defer f.Close()

	info, err := f.Stat()
	if err != nil || !info.Mode().IsRegular() || info.Size() == 0 || info.Size() > tool.MaxImageSourceBytes {
		return ""
	}
	var head [512]byte
	n, err := f.Read(head[:])
	if err != nil && err != io.EOF {
		return ""
	}
	if tool.ImageMIME(head[:n]) == "" {
		return ""
	}
	if _, err := f.Seek(0, io.SeekStart); err != nil {
		return ""
	}
	res, err := tool.ReadImage(context.Background(), f)
	if err != nil {
		return ""
	}
	if urls := res.Content.ImageURLs(); len(urls) > 0 {
		return urls[0]
	}
	return ""
}

func (s *backendRuntime) handleTurnEvent(ev code.TurnEvent) {
	if ev.Retry != nil {
		c := s.session(ev.SessionID)
		c.mu.Lock()
		c.state.Phase, c.state.Retry = "retrying", ev.Retry
		c.publishStateLocked()
		c.mu.Unlock()
		return
	}
	if ev.Compaction != nil {
		c := s.session(ev.SessionID)
		c.mu.Lock()
		c.compactedLocked(ev.InputID, *ev.Compaction)
		c.mu.Unlock()
		s.sendUsageIfChanged(ev.SessionID)
		return
	}
	if ev.StreamEvent != 0 {
		switch ev.StreamEvent {
		case harness.StreamEventReset:
			s.sendSession(ev.SessionID, Frame{Type: EvtStreamReset})
		case harness.StreamEventCommit:
			s.session(ev.SessionID).replaceHistory()
		}
		return
	}

	if ev.Message != nil {
		if ev.Message.Hidden || ev.Message.Role == harness.RoleUser {
			return
		}
		for _, c := range ev.Message.Content {
			if c.Hidden {
				continue
			}
			switch {
			case c.ToolCall != nil:
				display := displayTool(
					c.ToolCall.Name, c.ToolCall.Kind, c.ToolCall.Args, c.ToolCall.Locations,
					c.ToolCall.Presentation,
				)
				s.sendSession(ev.SessionID, Frame{
					Type:      EvtToolCall,
					ID:        c.ToolCall.ID,
					Name:      display.name,
					Kind:      display.kind,
					Args:      display.args,
					Locations: display.locations,
					Hint:      display.hint,
					Partial:   c.ToolCall.Partial,
				})
				if c.ToolCall.Partial {
					s.setSessionPhase(ev.SessionID, "thinking")
				} else {
					s.setSessionPhase(ev.SessionID, "tool_running")
				}

			case c.ToolResult != nil:
				display := displayTool(
					c.ToolResult.Name, c.ToolResult.Kind, c.ToolResult.Args, c.ToolResult.Locations,
					c.ToolResult.Presentation,
				)
				s.sendSession(ev.SessionID, Frame{
					Type:       EvtToolResult,
					ID:         c.ToolResult.ID,
					Name:       display.name,
					Kind:       display.kind,
					Args:       display.args,
					Locations:  display.locations,
					Hint:       display.hint,
					Content:    c.ToolResult.Content.Text(),
					ToolFailed: c.ToolResult.IsError,
				})

				for _, url := range c.ToolResult.Content.ImageURLs() {
					s.sendSession(ev.SessionID, Frame{Type: EvtImage, Content: url})
				}

				if s.Project.fileMonitor != nil {
					s.Project.fileMonitor.Notify()
				}
				s.sendSession(ev.SessionID, Frame{Type: EvtTasksChanged})

			case c.Reasoning != nil && c.Reasoning.Summary != "":
				s.setSessionPhase(ev.SessionID, "thinking")
				s.sendSession(ev.SessionID, Frame{
					Type: EvtReasoningDelta,
					ID:   c.Reasoning.ID,
					Part: c.Reasoning.Part,
					Text: c.Reasoning.Summary,
				})

			case c.AsText() != "":
				s.setSessionPhase(ev.SessionID, "streaming")
				s.sendSession(ev.SessionID, Frame{Type: EvtTextDelta, ID: c.TextID, Text: c.AsText()})
			}
			if c.File != nil && c.File.Data != "" {
				s.sendSession(ev.SessionID, Frame{Type: EvtImage, Content: c.File.Data})
			}
		}
		s.sendUsageIfChanged(ev.SessionID)
		return
	}

	if ev.State == "" {
		return
	}
	// A failure of the queue itself, such as one it could not save, ends no input.
	if ev.InputID == "" {
		if ev.Err != nil {
			s.sendSession(ev.SessionID, Frame{Type: EvtError, Message: ev.Err.Error()})
		}
		s.sendTurnSnapshot(ev.SessionID)
		return
	}
	// The turn's final usage and its failure belong to the turn, so they precede its end.
	if ev.Executed {
		s.sendUsageIfChanged(ev.SessionID)
	}
	if ev.State == code.TurnInputFailed && ev.Err != nil && !errors.Is(ev.Err, context.Canceled) {
		var login *code.LoginError
		if errors.As(ev.Err, &login) {
			s.session(ev.SessionID).setLoginError(login)
		}
		s.sendSession(ev.SessionID, Frame{Type: EvtError, Message: ev.Err.Error()})
	}
	entry := turnQueueEntry(ev.Input, ev.State, ev.Position)
	s.sendSession(ev.SessionID, Frame{Type: EvtTurnInput, Input: &entry})

	switch ev.State {
	case code.TurnInputActive:
		s.setSessionPhase(ev.SessionID, "thinking")
	case code.TurnInputCancelled:
		if ev.Executed {
			s.sendSession(ev.SessionID, Frame{Type: EvtError, Message: "Cancelled"})
		}
	}

	if ev.Executed {
		s.finalizeTurn(ev.SessionID)
	}
	s.sendTurnSnapshot(ev.SessionID)
}

func (s *backendRuntime) finalizeTurn(sid string) {
	if s.agent == nil {
		return
	}
	s.session(sid).replaceHistory()
	s.Project.flushFiles()
}

func snapshotHasActive(snapshot code.TurnSnapshot) bool {
	for _, input := range snapshot.Inputs {
		if input.State == code.TurnInputActive || input.State == code.TurnInputSteered {
			return true
		}
	}
	return false
}

func (s *backendRuntime) sendTurnSnapshot(sessionID string) {
	if s.turns == nil {
		return
	}
	c := s.session(sessionID)
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.state.Status == sessionDeleted {
		return
	}
	snapshot := s.turns.Snapshot(sessionID)
	queue := make([]TurnQueueEntry, 0, len(snapshot.Inputs))
	c.nextInput = ""
	for _, input := range snapshot.Inputs {
		if input.State == code.TurnInputActive {
			c.nextInput = input.ID
		}
		// Accepted active/steered inputs already belong to the transcript. Only
		// waiting user inputs are editable in the queue panel.
		if input.State != code.TurnInputQueued || input.Input.Origin == taskOrigin {
			continue
		}
		queue = append(queue, turnQueueEntry(input.Input, input.State, input.Position))
	}
	c.state.PendingInputs = queue
	c.state.CanSteer = snapshot.Features.Steer
	if snapshot.Error != nil {
		message := snapshot.Error.Error()
		c.state.Error = &message
	}
	switch {
	case snapshot.Compacting:
		c.state.Phase = "compacting"
	case !snapshotHasActive(snapshot):
		c.state.Phase = "idle"
	case c.state.Phase == "idle" || c.state.Phase == "compacting":
		c.state.Phase = "thinking"
	}
	c.publishStateLocked()
}

// isCompactCommand recognizes "/compact [focus]", which runs as a compaction turn.
func isCompactCommand(text string) bool {
	rest, ok := strings.CutPrefix(strings.TrimSpace(text), "/compact")
	return ok && (rest == "" || rest[0] == ' ' || rest[0] == '\n')
}

func compactFocus(text string) string {
	return strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(text), "/compact"))
}

func turnQueueEntry(input code.TurnInput, state code.TurnInputState, position int) TurnQueueEntry {
	display := visibleInput(code.CloneTurnInput(input))
	return TurnQueueEntry{ID: input.ID, State: string(state), Intent: string(input.Intent), Position: position, Text: display.Text, Files: display.Files, Images: display.Images, Origin: input.Origin, Compact: input.Compact, Source: display.Source}
}

func (s *backendRuntime) sendUsageIfChanged(sessionID string) {
	s.session(sessionID).refreshSettings()
}
