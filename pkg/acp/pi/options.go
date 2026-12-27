package pi

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"os"
	"strings"
	"time"

	"github.com/adrianliechti/wingman-agent/pkg/acp"
)

// loadSession takes ownership of the fresh process, including failed setups.
func (a *Agent) loadSession(ctx context.Context, proc *process, bridge *preparedMCPBridge, cwd string, servers []acp.McpServer) (*session, error) {
	s := newSession("", cwd, proc)
	s.cleanup = bridge.cleanup
	s.servers = servers
	a.mu.Lock()
	s.formElicitation = a.formElicitation
	a.mu.Unlock()
	ready := false
	defer func() {
		if !ready {
			s.close()
		}
	}()
	data, err := proc.getAvailableModels(ctx)
	if err != nil {
		return nil, err
	}
	s.models = parseAvailableModels(data)
	if len(s.models) == 0 {
		return nil, acp.NewAuthRequired(nil)
	}
	data, err = proc.getState(ctx)
	if err != nil {
		return nil, err
	}
	state := parseState(data)
	if state.SessionID == "" {
		return nil, errors.New("pi returned no session id")
	}
	s.id = acp.SessionId(state.SessionID)
	if err := s.refreshState(ctx, state); err != nil {
		return nil, err
	}
	s.commands = proc.availableCommands(ctx)
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	ready = true
	return s, nil
}

func (p *process) availableCommands(ctx context.Context) []acp.AvailableCommand {
	res, err := p.requestWithin(ctx, map[string]any{"type": "get_commands"}, time.Second)
	var data struct {
		Commands []struct{ Name, Description string } `json:"commands"`
	}
	if err != nil || json.Unmarshal(res.Data, &data) != nil {
		return nil
	}
	seen := map[string]bool{}
	var commands []acp.AvailableCommand
	for _, cmd := range data.Commands {
		name := strings.TrimSpace(strings.TrimPrefix(cmd.Name, "/"))
		if name == "" || seen[name] {
			continue
		}
		seen[name] = true
		commands = append(commands, acp.AvailableCommand{Name: name, Description: cmd.Description})
	}
	return commands
}

func (a *Agent) SessionOptions(ctx context.Context, p acp.SessionOptionsRequest) (acp.SessionOptionsResponse, error) {
	var result acp.SessionOptionsResponse
	cwd, _, err := acp.NormalizeSessionRoots(p.Cwd, nil)
	if err != nil {
		return result, err
	}
	// Ask a non-persisting process for the catalog. Never open the original
	// session file in Pi: even opening it can append a model change.
	args := []string{"--no-session", "--no-mcp", "--no-extensions"}
	if p.SessionId != nil {
		if s := a.lookup(*p.SessionId); s != nil && !s.isClosed() {
			return acp.SessionOptionsResponse{ConfigOptions: s.configOptions(), AvailableCommands: s.commands}, nil
		}
		file, ok := findSessionFile(a.opts.SessionsDir, string(*p.SessionId))
		if !ok {
			return result, acp.SessionNotFound(*p.SessionId)
		}
		args = append(args, a.storedOptions(file.Path)...)
	}
	proc, bridge, err := a.spawnSessionProcess(ctx, cwd, args, nil)
	if err != nil {
		return result, err
	}
	s, err := a.loadSession(ctx, proc, bridge, cwd, nil)
	if err != nil {
		return result, err
	}
	defer s.close()
	return acp.SessionOptionsResponse{ConfigOptions: s.configOptions(), AvailableCommands: s.commands}, nil
}

// Pi stores a tree, so a model change in an abandoned branch is not the
// current model. Keep just the small amount of metadata needed to follow
// parentId from the active leaf.
func (a *Agent) storedOptions(path string) []string {
	f, err := os.Open(path)
	if err != nil {
		return nil
	}
	defer f.Close()
	type setting struct{ parent, provider, model, thinking string }
	entries := map[string]setting{}
	var leaf string
	scan := bufio.NewScanner(f)
	scan.Buffer(nil, 32<<20)
	for scan.Scan() {
		var e struct {
			Type, ID, ParentID, Provider, ModelID, ThinkingLevel string
			Message                                              struct{ Role, Provider, Model string }
		}
		if json.Unmarshal(scan.Bytes(), &e) != nil || e.ID == "" || e.Type == "session" {
			continue
		}
		entry := setting{parent: e.ParentID}
		switch e.Type {
		case "model_change":
			entry.provider, entry.model = e.Provider, e.ModelID
		case "thinking_level_change":
			entry.thinking = e.ThinkingLevel
		case "message":
			if e.Message.Role == "assistant" {
				entry.provider, entry.model = e.Message.Provider, e.Message.Model
			}
		}
		entries[e.ID] = entry
		leaf = e.ID
	}
	var provider, model, thinking string
	for leaf != "" {
		e, ok := entries[leaf]
		if !ok {
			break
		}
		delete(entries, leaf)
		if model == "" && e.model != "" {
			provider, model = e.provider, e.model
		}
		if thinking == "" {
			thinking = e.thinking
		}
		leaf = e.parent
	}
	var args []string
	// A Wingman gateway must not switch back to a native provider because
	// a session named one.
	for i, arg := range a.opts.Args {
		if arg == "--provider" && i+1 < len(a.opts.Args) && a.opts.Args[i+1] != provider {
			model = ""
		}
	}
	if provider != "" && model != "" {
		args = append(args, "--provider", provider, "--model", model)
	}
	if thinking != "" {
		args = append(args, "--thinking", thinking)
	}
	return args
}

func (a *Agent) SetSessionTitle(ctx context.Context, p acp.SetSessionTitleRequest) (acp.SetSessionTitleResponse, error) {
	var result acp.SetSessionTitleResponse
	title, err := acp.NormalizeSessionTitle(p.Title)
	if err != nil {
		return result, err
	}
	if s := a.lookup(p.SessionId); s != nil && !s.isClosed() {
		s.titleMu.Lock()
		defer s.titleMu.Unlock()
		if err := s.proc.setSessionName(ctx, title); err != nil {
			return result, err
		}
		s.mu.Lock()
		s.autoTitle = false
		s.title = title
		s.mu.Unlock()
	} else {
		file, ok := findSessionFile(a.opts.SessionsDir, string(p.SessionId))
		if !ok {
			return result, acp.SessionNotFound(p.SessionId)
		}
		// Use Pi's native append operation without registering a live session.
		args := []string{"--session", file.Path, "--no-extensions", "--no-mcp", "--no-context-files"}
		proc, bridge, err := a.spawnSessionProcess(ctx, file.Cwd, append(args, a.storedOptions(file.Path)...), nil)
		if err != nil {
			return result, err
		}
		defer bridge.cleanup()
		defer proc.dispose()
		data, err := proc.getState(ctx)
		if err != nil {
			return result, err
		}
		if parseState(data).SessionID != string(p.SessionId) {
			return result, acp.SessionNotFound(p.SessionId)
		}
		if err := proc.setSessionName(ctx, title); err != nil {
			return result, err
		}
	}
	return acp.SetSessionTitleResponse{Title: title}, nil
}
