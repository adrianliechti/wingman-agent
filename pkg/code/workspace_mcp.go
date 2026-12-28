package code

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"path/filepath"
	"slices"
	"strings"

	"github.com/adrianliechti/wingman-agent/pkg/mcp"
)

type MCPServer struct {
	Name      string
	Transport string
	Target    string
	Scope     string
	Path      string // the file or directory that declares it

	Enablement MCPEnablement

	State mcp.State
	Error string

	// Login is what a server that requires a login asked for. It stays while the
	// connection is retried, as a login may arrive just then.
	Login *mcp.LoginRequirement

	Tools []MCPTool
}

type MCPTool struct {
	Name        string
	Description string
}

// MCPServers lists every configured server with its connection state and tools.
func (w *Workspace) MCPServers() []MCPServer {
	w.mu.RLock()
	manager := w.MCP
	toolsByServer := maps.Clone(w.mcpToolsByServer)
	enablements := w.mcpEnablement
	w.mu.RUnlock()
	if manager == nil {
		return nil
	}

	configs, trustRequired := manager.Configured()
	names := slices.Collect(maps.Keys(configs))
	for name := range manager.Sessions() {
		if _, ok := configs[name]; !ok {
			names = append(names, name)
		}
	}
	slices.Sort(names)

	servers := make([]MCPServer, 0, len(names))
	for _, name := range names {
		status := manager.Status(name)
		server := MCPServer{
			Name:       name,
			State:      status.State,
			Error:      status.Error,
			Enablement: enablements.of(name),
			Path:       w.RootPath,
		}
		if status.State == mcp.StateLoginRequired || status.State == mcp.StateConnecting {
			server.Login = manager.LoginRequirement(name)
		}
		if config, ok := configs[name]; ok {
			server.Transport = config.Kind()
			server.Target = config.Target()
			server.Scope = w.mcpScope(trustRequired[name])
			if path, err := w.MCPConfigPath(server.Scope); err == nil {
				server.Path = path
			} else if config.Dir != "" {
				server.Path = config.Dir
			}
		}
		if !manager.Offers(name) {
			delete(toolsByServer, name)
		}
		for _, t := range toolsByServer[name] {
			server.Tools = append(server.Tools, MCPTool{
				Name:        strings.TrimPrefix(t.Name, name+"_"),
				Description: t.Description,
			})
		}
		servers = append(servers, server)
	}
	return servers
}

// ReloadMCP rereads the configuration files and disconnects the servers that
// were removed or changed. InitMCP connects the rest. An unreadable file
// leaves the running servers as they are.
func (w *Workspace) ReloadMCP() error {
	w.mcpReloadMu.Lock()
	defer w.mcpReloadMu.Unlock()

	w.mu.RLock()
	manager := w.MCP
	w.mu.RUnlock()
	if manager == nil {
		return errors.New("MCP is not available in this workspace")
	}
	servers, trustRequired, err := loadMCPServers(w.RootPath, w.Plugins)
	if err != nil {
		return err
	}
	w.dropMCPTools(manager.Update(servers, trustRequired)...)
	for name := range servers {
		if manager.Status(name).State == mcp.StateStopped {
			manager.Release(name)
		}
	}
	err = w.applyMCPEnablement(manager)
	w.notifyMCPChanged()
	return err
}

func (w *Workspace) dropMCPTools(names ...string) {
	if len(names) == 0 {
		return
	}
	w.mu.Lock()
	defer w.mu.Unlock()
	// Readers may still hold the previous map.
	tools := maps.Clone(w.mcpToolsByServer)
	for _, name := range names {
		delete(tools, name)
	}
	w.mcpToolsByServer = tools
}

// StopMCPServer disconnects a server until it is started or the configuration
// is reloaded.
func (w *Workspace) StopMCPServer(name string) error {
	manager, err := w.mcpServer(name)
	if err != nil {
		return err
	}
	if manager.Status(name).State == mcp.StateDisabled {
		return nil
	}
	manager.Hold(name, mcp.StateStopped)
	w.dropMCPTools(name)
	w.notifyMCPChanged()
	return nil
}

// RestartMCPServer lets a server connect afresh with the next InitMCP.
func (w *Workspace) RestartMCPServer(name string) error {
	manager, err := w.mcpServer(name)
	if err != nil {
		return err
	}
	if manager.Status(name).State == mcp.StateDisabled {
		return fmt.Errorf("MCP server %q is disabled", name)
	}
	manager.Release(name)
	w.dropMCPTools(name)
	w.notifyMCPChanged()
	return nil
}

func (w *Workspace) mcpServer(name string) (*mcp.Manager, error) {
	w.mu.RLock()
	manager := w.MCP
	w.mu.RUnlock()
	if manager != nil {
		servers, _ := manager.Configured()
		if _, ok := servers[name]; ok {
			return manager, nil
		}
	}
	return nil, fmt.Errorf("MCP server %q not found", name)
}

// TrustProjectMCP approves one exact project server configuration, for a
// person who just entered it.
func (w *Workspace) TrustProjectMCP(ctx context.Context, name string, server mcp.ServerConfig) error {
	if err := w.lockMCPCatalog(ctx); err != nil {
		return err
	}
	defer w.unlockMCPCatalog()
	fingerprint, err := w.mcpFingerprint(name, projectMCPConfigPath(w.RootPath), server)
	if err != nil {
		return err
	}
	return w.trustMCP(fingerprint)
}

// ForgetMCPDenials lets servers that were declined ask for approval again.
func (w *Workspace) ForgetMCPDenials(ctx context.Context) error {
	if err := w.lockMCPCatalog(ctx); err != nil {
		return err
	}
	defer w.unlockMCPCatalog()
	maps.DeleteFunc(w.mcpTrustDecisions, func(_ string, allowed bool) bool { return !allowed })
	return nil
}

// MCPConfigPath returns the file that holds the servers of a scope.
func (w *Workspace) MCPConfigPath(scope string) (string, error) {
	switch scope {
	case "global":
		if path := globalMCPConfigPath(); path != "" {
			return path, nil
		}
		return "", errors.New("cannot resolve the global mcp.json path")
	case "project":
		return projectMCPConfigPath(w.RootPath), nil
	}
	return "", fmt.Errorf("unknown scope %q (use global or project)", scope)
}

// SetMCPChangedHandler reports changes to what MCPServers returns.
func (w *Workspace) SetMCPChangedHandler(handler func()) {
	w.mu.Lock()
	w.mcpChanged = handler
	manager := w.MCP
	w.mu.Unlock()
	if manager != nil {
		manager.SetStatusChangedHandler(handler)
	}
}

func (w *Workspace) notifyMCPChanged() {
	w.mu.RLock()
	handler := w.mcpChanged
	w.mu.RUnlock()
	if handler != nil {
		handler()
	}
}

func projectMCPConfigPath(workDir string) string {
	return filepath.Join(workDir, "mcp.json")
}

// Only project and plugin servers carry a trust source; see loadMCP.
func (w *Workspace) mcpScope(source string) string {
	switch source {
	case "":
		return "global"
	case projectMCPConfigPath(w.RootPath):
		return "project"
	default:
		return "plugin"
	}
}
