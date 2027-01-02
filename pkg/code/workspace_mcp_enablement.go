package code

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"path/filepath"

	"github.com/adrianliechti/wingman-agent/internal/statefile"
	"github.com/adrianliechti/wingman-agent/pkg/layout"
	"github.com/adrianliechti/wingman-agent/pkg/mcp"
	"github.com/adrianliechti/wingman-agent/pkg/vfs"
)

// MCPEnablement holds the explicit decisions about one server. The
// workspace's wins; a server without any is enabled.
type MCPEnablement struct {
	Global    *bool
	Workspace *bool
}

func (e MCPEnablement) Enabled() bool {
	switch {
	case e.Workspace != nil:
		return *e.Workspace
	case e.Global != nil:
		return *e.Global
	}
	return true
}

// mcpEnablements are the decisions by server name. The maps are replaced, never changed.
type mcpEnablements struct {
	global, workspace map[string]bool
}

func (e mcpEnablements) of(name string) MCPEnablement {
	var result MCPEnablement
	if enabled, ok := e.global[name]; ok {
		result.Global = &enabled
	}
	if enabled, ok := e.workspace[name]; ok {
		result.Workspace = &enabled
	}
	return result
}

func (w *Workspace) mcpEnablementPaths() (global, workspace string, err error) {
	global, err = layout.WingmanPathIn(w.System(), "mcp-enablement.json")
	return global, filepath.Join(w.StateDir(), "mcp-enablement.json"), err
}

// SetMCPEnablement stores the decisions about a server, configured already or
// not, and disconnects or releases it; InitMCP completes a connection.
func (w *Workspace) SetMCPEnablement(name string, enablement MCPEnablement) error {
	w.mu.RLock()
	manager := w.MCP
	w.mu.RUnlock()
	if manager == nil {
		return errors.New("MCP is not available in this workspace")
	}
	global, workspace, err := w.mcpEnablementPaths()
	if err != nil {
		return err
	}
	w.mcpReloadMu.Lock()
	defer w.mcpReloadMu.Unlock()
	if err := errors.Join(w.storeEnablement(global, name, enablement.Global), w.storeEnablement(workspace, name, enablement.Workspace)); err != nil {
		return err
	}
	err = w.applyMCPEnablement(manager)
	w.notifyMCPChanged()
	return err
}

// applyMCPEnablement rereads the decisions and holds or releases the servers.
func (w *Workspace) applyMCPEnablement(manager *mcp.Manager) error {
	globalPath, workspacePath, err := w.mcpEnablementPaths()
	if err != nil {
		return err
	}
	global, globalErr := w.readEnablement(globalPath)
	workspace, workspaceErr := w.readEnablement(workspacePath)
	if err := errors.Join(globalErr, workspaceErr); err != nil {
		return err
	}
	enablements := mcpEnablements{global: global, workspace: workspace}
	w.mu.Lock()
	w.mcpEnablement = enablements
	w.mu.Unlock()

	servers, _ := manager.Configured()
	for name := range servers {
		disabled := manager.Status(name).State == mcp.StateDisabled
		switch enabled := enablements.of(name).Enabled(); {
		case !enabled && !disabled:
			manager.Hold(name, mcp.StateDisabled)
			w.dropMCPTools(name)
		case enabled && disabled:
			manager.Release(name)
		}
	}
	return nil
}

func (w *Workspace) readEnablement(path string) (map[string]bool, error) {
	data, err := vfs.ReadFile(w.System(), path)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var result map[string]bool
	if err := json.Unmarshal(data, &result); err != nil {
		return nil, fmt.Errorf("%s: %w", path, err)
	}
	return result, nil
}

func (w *Workspace) storeEnablement(path, name string, enabled *bool) error {
	stored, err := w.readEnablement(path)
	if err != nil {
		return err
	}
	current, ok := stored[name]
	if enabled == nil && !ok || enabled != nil && ok && current == *enabled {
		return nil
	}
	if stored == nil {
		stored = map[string]bool{}
	}
	if enabled == nil {
		delete(stored, name)
	} else {
		stored[name] = *enabled
	}
	data, err := json.Marshal(stored)
	if err != nil {
		return err
	}
	return statefile.Save(w.System(), path, data)
}
