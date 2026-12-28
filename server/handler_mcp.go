package server

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"net/http"
	"net/url"
	"os"
	"slices"
	"strings"
	"sync"

	"github.com/adrianliechti/wingman-agent/pkg/code"
	"github.com/adrianliechti/wingman-agent/pkg/mcp"
	"github.com/adrianliechti/wingman-agent/server/ahp"
)

// mcpConfigMu serializes edits: several projects share the global file.
var mcpConfigMu sync.Mutex

type MCPServerEntry struct {
	Name      string         `json:"name"`
	Transport string         `json:"transport,omitempty"`
	Target    string         `json:"target,omitempty"`
	Scope     string         `json:"scope,omitempty"`
	State     string         `json:"state"`
	Error     string         `json:"error,omitempty"`
	Tools     []MCPToolEntry `json:"tools"`

	// Config is set for servers from a global or project mcp.json, which can be edited.
	Config *MCPServerSettings `json:"config,omitempty"`
}

// MCPServerSettings is what an editor starts from. Header and environment
// values stay on the host, and the URL omits its credentials.
type MCPServerSettings struct {
	URL     string   `json:"url,omitempty"`
	Command string   `json:"command,omitempty"`
	Args    []string `json:"args,omitempty"`
	Env     []string `json:"env,omitempty"`
	Headers []string `json:"headers,omitempty"`
}

type MCPToolEntry struct {
	Name        string `json:"name"`
	Description string `json:"description,omitempty"`
}

func (s *Server) handleMCPServers(w http.ResponseWriter, r *http.Request) {
	servers := s.Project.workspace.MCPServers()
	stored := map[string]map[string]mcp.ServerConfig{}
	for _, scope := range []string{"global", "project"} {
		if path, err := s.Project.workspace.MCPConfigPath(scope); err == nil {
			if config, err := mcp.LoadConfig(path); err == nil {
				stored[scope] = config.Servers
			}
		}
	}
	result := make([]MCPServerEntry, 0, len(servers))
	for _, server := range servers {
		entry := MCPServerEntry{
			Name:      server.Name,
			Transport: server.Transport,
			Target:    server.Target,
			Scope:     server.Scope,
			State:     string(server.State),
			Error:     server.Error,
			Tools:     make([]MCPToolEntry, 0, len(server.Tools)),
		}
		for _, tool := range server.Tools {
			entry.Tools = append(entry.Tools, MCPToolEntry{Name: tool.Name, Description: tool.Description})
		}
		if config, ok := stored[server.Scope][server.Name]; ok {
			entry.Config = &MCPServerSettings{
				Command: config.Command,
				Args:    config.Args,
				Env:     slices.Sorted(maps.Keys(config.Env)),
				Headers: slices.Sorted(maps.Keys(config.Headers)),
			}
			if config.URL != "" {
				entry.Config.URL = config.Target()
			}
		}
		result = append(result, entry)
	}
	writeJSON(w, result)
}

type mcpServerRequest struct {
	Name  string `json:"name"`
	Scope string `json:"scope"`

	// Create refuses to replace a server that exists.
	Create bool `json:"create,omitempty"`

	Transport string   `json:"transport,omitempty"`
	URL       string   `json:"url,omitempty"`
	Command   string   `json:"command,omitempty"`
	Args      []string `json:"args,omitempty"` // left out, the stored ones stay

	// A null value keeps the stored one.
	Env     map[string]*string `json:"env,omitempty"`
	Headers map[string]*string `json:"headers,omitempty"`
}

func (s *Server) saveMCPServer(_ context.Context, request mcpServerRequest) (any, error) {
	p := s.Project
	path, err := p.workspace.MCPConfigPath(request.Scope)
	if err != nil {
		return nil, ahp.InvalidParams(err.Error())
	}
	if request.Name == "" || strings.ContainsAny(request.Name, " \t\r\n/\\") {
		return nil, ahp.InvalidParams("use a name without spaces or slashes")
	}

	server, err := request.save(p.workspace, path)
	if err != nil {
		return nil, err
	}
	var trust func(context.Context) error
	if request.Scope == "project" {
		trust = func(ctx context.Context) error {
			return p.workspace.TrustProjectMCP(ctx, request.Name, server)
		}
	}
	return struct{}{}, p.applyMCP(request.Scope, trust)
}

// save writes the server to the file at path.
func (request mcpServerRequest) save(workspace *code.Workspace, path string) (server mcp.ServerConfig, err error) {
	mcpConfigMu.Lock()
	defer mcpConfigMu.Unlock()

	stored := map[string]mcp.ServerConfig{}
	config, err := mcp.LoadConfig(path)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return server, err
	}
	if err == nil && config.Servers != nil {
		stored = config.Servers
	}
	previous, exists := stored[request.Name]
	if request.Create {
		for _, server := range workspace.MCPServers() {
			exists = exists || server.Name == request.Name
		}
		if exists {
			return server, fmt.Errorf("an MCP server named %q already exists", request.Name)
		}
	} else if !exists {
		return server, fmt.Errorf("MCP server %q no longer exists", request.Name)
	}

	server, err = request.config(previous)
	if err != nil {
		return server, ahp.InvalidParams(err.Error())
	}
	// Loading drops a server identical to another, so it would never show up.
	for name, other := range stored {
		if name != request.Name && len(mcp.Dedup(map[string]mcp.ServerConfig{name: other, request.Name: server}, nil)) > 0 {
			return server, fmt.Errorf("MCP server %q already has this configuration", name)
		}
	}
	if request.Create {
		// A decision about a removed server of that name does not carry over.
		if err := workspace.SetMCPEnablement(request.Name, code.MCPEnablement{}); err != nil {
			return server, err
		}
	}
	return server, mcp.SaveServer(path, request.Name, server)
}

func (r mcpServerRequest) config(previous mcp.ServerConfig) (mcp.ServerConfig, error) {
	var server mcp.ServerConfig
	var err error
	switch r.Transport {
	case "stdio":
		server.Command = strings.TrimSpace(r.Command)
		if server.Command == "" {
			return server, errors.New("a command is required")
		}
		server.Args = r.Args
		if r.Args == nil {
			server.Args = previous.Args
		}
		server.Env, err = keepValues(r.Env, previous.Env)
	case "http", "sse":
		server.URL = strings.TrimSpace(r.URL)
		if previous.URL != "" && server.URL == previous.Target() {
			server.URL = previous.URL
		} else if strings.Contains(server.URL, "[redacted]") {
			return server, errors.New("replace [redacted] in the URL with its actual value")
		}
		endpoint, parseErr := url.Parse(server.URL)
		if parseErr != nil || endpoint.Host == "" || endpoint.Scheme != "http" && endpoint.Scheme != "https" {
			return server, errors.New("enter a URL that starts with http:// or https://")
		}
		if r.Transport == "sse" {
			server.Transport = "sse"
		}
		server.OAuth = previous.OAuth
		server.Headers, err = keepValues(r.Headers, previous.Headers)
	default:
		return server, fmt.Errorf("unknown transport %q (use http, sse or stdio)", r.Transport)
	}
	return server, err
}

func keepValues(values map[string]*string, previous map[string]string) (map[string]string, error) {
	if len(values) == 0 {
		return nil, nil
	}
	result := make(map[string]string, len(values))
	for name, value := range values {
		if strings.TrimSpace(name) == "" {
			return nil, errors.New("every value needs a name")
		}
		if value != nil {
			result[name] = *value
			continue
		}
		kept, ok := previous[name]
		if !ok {
			return nil, fmt.Errorf("enter a value for %s", name)
		}
		result[name] = kept
	}
	return result, nil
}

type mcpServerName struct {
	Name  string `json:"name"`
	Scope string `json:"scope"`
}

func (s *Server) removeMCPServer(_ context.Context, request mcpServerName) (any, error) {
	path, err := s.Project.workspace.MCPConfigPath(request.Scope)
	if err != nil {
		return nil, ahp.InvalidParams(err.Error())
	}
	mcpConfigMu.Lock()
	_, err = mcp.RemoveServer(path, request.Name)
	mcpConfigMu.Unlock()
	if err != nil {
		return nil, err
	}
	return struct{}{}, s.Project.applyMCP(request.Scope, nil)
}

// enableMCPServer decides for this workspace.
func (s *Server) enableMCPServer(_ context.Context, request struct {
	Name    string `json:"name"`
	Enabled bool   `json:"enabled"`
}) (any, error) {
	for _, server := range s.Project.workspace.MCPServers() {
		if server.Name == request.Name {
			enablement := server.Enablement
			enablement.Workspace = &request.Enabled
			return struct{}{}, s.Project.setMCPEnablement(request.Name, enablement)
		}
	}
	return nil, fmt.Errorf("MCP server %q not found", request.Name)
}

// reloadMCPServers picks up edits made outside, and retries servers that
// failed or were declined.
func (s *Server) reloadMCPServers(context.Context, struct{}) (any, error) {
	return struct{}{}, s.Project.reloadMCP(s.Project.workspace.ForgetMCPDenials)
}

func (s *Server) loginMCPServer(ctx context.Context, request struct {
	Name string `json:"name"`
}) (any, error) {
	p := s.Project
	if !p.beginOperation() {
		return nil, errors.New("the workspace is closing")
	}
	defer p.operations.Done()
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	defer context.AfterFunc(p.ctx, cancel)()

	// Only a server that asked for a login gets here, so its source is approved.
	if !slices.ContainsFunc(p.workspace.MCPServers(), func(server code.MCPServer) bool {
		return server.Name == request.Name && (server.State == mcp.StateLoginRequired || server.Login != nil)
	}) {
		return nil, fmt.Errorf("MCP server %q does not need a login", request.Name)
	}
	servers, _ := p.workspace.MCP.Configured()
	result, err := mcp.Login(ctx, servers[request.Name], mcp.LoginOptions{})
	if err != nil {
		return nil, mcp.Redact(err)
	}
	_ = result.Session.Close()
	p.connectMCP(nil)
	return struct{}{}, nil
}

// applyMCP reloads the projects that read the scope's file.
func (p *Project) applyMCP(scope string, before func(context.Context) error) error {
	err := p.reloadMCP(before)
	if scope == "global" {
		p.reloadOtherMCP()
	}
	if err != nil {
		return fmt.Errorf("saved, but the servers could not be reloaded: %w", err)
	}
	return nil
}

func (p *Project) reloadOtherMCP() {
	for _, other := range p.host.loaded() {
		if other == p || other.workspace == nil {
			continue
		}
		if err := other.reloadMCP(nil); err != nil {
			fmt.Fprintf(os.Stderr, "MCP reload warning: %s: %v\n", other.dir, err)
		}
	}
}

func (p *Project) reloadMCP(before func(context.Context) error) error {
	if err := p.workspace.ReloadMCP(); err != nil {
		return err
	}
	p.connectMCP(before)
	return nil
}

// connectMCP connects in the background, after before when it is set; clients
// follow through mcp_changed.
func (p *Project) connectMCP(before func(context.Context) error) {
	if !p.beginOperation() {
		return
	}
	go func() {
		defer p.operations.Done()
		if before != nil {
			if err := before(p.ctx); err != nil && p.ctx.Err() == nil {
				fmt.Fprintf(os.Stderr, "MCP approval warning: %v\n", err)
			}
		}
		if err := p.workspace.InitMCP(p.ctx); err != nil && p.ctx.Err() == nil {
			fmt.Fprintf(os.Stderr, "MCP init warning: %v\n", err)
		}
	}()
}
