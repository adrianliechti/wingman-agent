package code

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"path/filepath"
	"slices"
	"strings"
	"sync"

	"github.com/adrianliechti/wingman-agent/internal/statefile"
	"github.com/adrianliechti/wingman-agent/pkg/harness/hook/external"
	"github.com/adrianliechti/wingman-agent/pkg/mcp"
	"github.com/adrianliechti/wingman-agent/pkg/vfs"
)

// approveMCP runs under the MCP catalog gate. Approval is bound to the exact loaded
// configuration and working directory, and stored outside the repository.
func (w *Workspace) approveMCP(ctx context.Context, manager *mcp.Manager, ui UI, name string, server mcp.ServerConfig) error {
	_, trustRequired := manager.Configured()
	source := trustRequired[name]
	fingerprint, err := w.mcpFingerprint(name, source, server)
	if err != nil {
		return err
	}
	if w.mcpTrustDecisions == nil {
		w.mcpTrustDecisions = map[string]bool{}
	}
	if allowed, ok := w.mcpTrustDecisions[fingerprint]; ok {
		if allowed {
			return nil
		}
		return fmt.Errorf("MCP server %s was not approved; reload the MCP servers or restart to reconsider", name)
	}
	trusted, err := readTrustFile(w.System(), w.mcpTrustPath())
	if err != nil {
		return fmt.Errorf("read MCP approvals: %w", err)
	}
	if trusted[fingerprint] {
		w.mcpTrustDecisions[fingerprint] = true
		return nil
	}
	if ui == nil {
		return fmt.Errorf("MCP server %s needs approval of %s before it can connect", name, source)
	}
	description := server.URL
	if server.Command != "" {
		description = strings.Join(append([]string{server.Command}, server.Args...), " ")
	}
	dir := server.Dir
	if dir == "" {
		dir = w.RootPath
	}
	message := fmt.Sprintf("Allow MCP server %q from %s?\n\n%s\nWorking directory: %s\n\nThis configuration can execute code or contact its server. Approval is remembered for this exact configuration.", name, source, description, dir)
	if len(server.Env) > 0 {
		message += "\nEnvironment overrides: " + strings.Join(slices.Sorted(maps.Keys(server.Env)), ", ")
	}
	allowed, err := ui.Confirm(ctx, message)
	if err != nil {
		return err
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	if !allowed {
		w.mcpTrustDecisions[fingerprint] = false
		return fmt.Errorf("MCP server %s was not approved", name)
	}
	return w.trustMCP(fingerprint)
}

func (w *Workspace) mcpTrustPath() string {
	return filepath.Join(w.StateDir(), "mcp-trust.json")
}

func (w *Workspace) mcpFingerprint(name, source string, server mcp.ServerConfig) (string, error) {
	config, err := json.Marshal(struct {
		Workspace string
		Name      string
		Source    string
		Directory string
		Config    mcp.ServerConfig
	}{w.RootPath, name, source, server.Dir, server})
	if err != nil {
		return "", err
	}
	return fmt.Sprintf("%x", sha256.Sum256(config)), nil
}

// trustMCP remembers an approval. Caller holds the MCP catalog gate.
func (w *Workspace) trustMCP(fingerprint string) error {
	trusted, err := readTrustFile(w.System(), w.mcpTrustPath())
	if err != nil {
		return err
	}
	trusted[fingerprint] = true
	if err := writeTrustFile(w.System(), w.mcpTrustPath(), trusted); err != nil {
		return err
	}
	if w.mcpTrustDecisions == nil {
		w.mcpTrustDecisions = map[string]bool{}
	}
	w.mcpTrustDecisions[fingerprint] = true
	return nil
}

// HookTrust stores approved hook fingerprints outside the repository.
func (w *Workspace) HookTrust() external.TrustStore {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.hookTrust == nil {
		w.hookTrust = &trustFile{fsys: w.System(), path: filepath.Join(w.StateDir(), "hook-trust.json")}
	}
	return w.hookTrust
}

type trustFile struct {
	fsys vfs.System
	mu   sync.Mutex
	path string
}

func (t *trustFile) Trusted(fingerprint string) bool {
	t.mu.Lock()
	defer t.mu.Unlock()
	trusted, err := readTrustFile(t.fsys, t.path)
	return err == nil && trusted[fingerprint]
}

func (t *trustFile) Trust(fingerprint string) error {
	t.mu.Lock()
	defer t.mu.Unlock()
	trusted, err := readTrustFile(t.fsys, t.path)
	if err != nil {
		return err
	}
	trusted[fingerprint] = true
	return writeTrustFile(t.fsys, t.path, trusted)
}

func readTrustFile(fsys vfs.System, path string) (map[string]bool, error) {
	trusted := map[string]bool{}
	data, err := vfs.ReadFile(fsys, path)
	if errors.Is(err, fs.ErrNotExist) {
		return trusted, nil
	}
	if err != nil {
		return nil, err
	}
	if err := json.Unmarshal(data, &trusted); err != nil {
		return nil, err
	}
	if trusted == nil {
		trusted = map[string]bool{}
	}
	return trusted, nil
}

func writeTrustFile(fsys vfs.System, path string, trusted map[string]bool) error {
	data, err := json.Marshal(trusted)
	if err != nil {
		return err
	}
	return statefile.Save(fsys, path, data)
}
