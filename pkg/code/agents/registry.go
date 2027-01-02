package agents

import (
	"context"
	"errors"
	"fmt"
	"io"
	"strings"
	"sync"

	"github.com/adrianliechti/wingman-agent/internal/hostenv"
	"github.com/adrianliechti/wingman-agent/internal/hostmcp"
	"github.com/adrianliechti/wingman-agent/pkg/acp"
	"github.com/adrianliechti/wingman-agent/pkg/acp/agy"
	"github.com/adrianliechti/wingman-agent/pkg/acp/claude"
	"github.com/adrianliechti/wingman-agent/pkg/acp/codex"
	"github.com/adrianliechti/wingman-agent/pkg/acp/copilot"
	"github.com/adrianliechti/wingman-agent/pkg/acp/pi"
	"github.com/adrianliechti/wingman-agent/pkg/acp/v1"
	"github.com/adrianliechti/wingman-agent/pkg/code"
	host "github.com/adrianliechti/wingman-agent/pkg/code/acp"
	"github.com/adrianliechti/wingman-agent/pkg/external"
	agycli "github.com/adrianliechti/wingman-agent/pkg/external/agy"
	claudecli "github.com/adrianliechti/wingman-agent/pkg/external/claude"
	codexcli "github.com/adrianliechti/wingman-agent/pkg/external/codex"
	"github.com/adrianliechti/wingman-agent/pkg/external/opencode"
	picli "github.com/adrianliechti/wingman-agent/pkg/external/pi"
)

type Constructor func(context.Context, *code.Workspace) (code.Agent, error)

type Registration struct {
	ID          string
	Name        string
	Constructor Constructor
	// AllFolders says that one running agent lists the sessions of every
	// folder, so a host need not start it in each project to list them.
	AllFolders bool
}

func ID(name string) string {
	return strings.Join(strings.Fields(strings.ToLower(name)), "-")
}

func nativeClaudeOptions(root string, env []string) claude.Options {
	return claude.Options{Cwd: root, Env: env, Args: claudecli.HostArgs(hostmcp.Name), Stderr: io.Discard}
}

func nativeCodexOptions(root string, env []string) codex.Options {
	// Process-local overrides also apply to resumed threads. Use --config
	// because --disable rejects feature names unknown to older Codex CLIs.
	return codex.Options{Dir: root, Env: env, Stderr: io.Discard, ExtraArgs: []string{
		"--config", "features.browser_use=false",
		"--config", "features.browser_use_external=false",
		"--config", "features.browser_use_full_cdp_access=false",
		"--config", "features.computer_use=false",
	}}
}

func nativeCopilotOptions(path, root string, env []string) copilot.Options {
	// Leave the GitHub and WorkIQ servers alone. Copilot renamed its
	// browser integration, and computer-use is a separate server.
	return copilot.Options{Path: path, Dir: root, Env: env, Stderr: io.Discard, ExtraArgs: []string{
		"--disable-mcp-server=browser-use", "--disable-mcp-server=github-copilot-browser",
		"--disable-mcp-server=computer-use",
	}}
}

func nativePiOptions(env []string) pi.Options {
	return pi.Options{
		Path:        picli.BinPath(),
		Env:         env,
		Stderr:      io.Discard,
		SessionsDir: picli.NativeSessionsDir(),
	}
}

// inProcessAgent is an agent's adapter that runs in this process: the host
// serves it over ACP, and closes it when it is done with it.
type inProcessAgent interface {
	acp.Agent
	Close() error
}

// newExternal starts an external ACP agent. A start that fails returns no
// agent: a nil *host.Agent in a code.Agent is not nil, and closing it would
// panic the host.
//
// An agent answers with the protocol version it speaks only once it runs, so
// one that speaks ACP v1 is started again behind a bridge, and the next time
// at once.
func newExternal(ctx context.Context, ws *code.Workspace, def code.AgentDef) (code.Agent, error) {
	if !hostenv.CanExecute(ws.System()) {
		return nil, errors.ErrUnsupported
	}
	key := strings.Join(append([]string{def.Command}, def.Args...), "\x00")
	if _, known := speaksV1.Load(key); !known {
		a, err := host.New(ctx, ws, def)
		if err == nil {
			return a, nil
		}
		if !acp.SpeaksV1(err) {
			return nil, err
		}
	}
	env := external.MergeEnv(nil, def.Env)
	bridge := v1.New(v1.Options{Name: def.Name, Path: def.Command, Args: def.Args, Dir: ws.RootPath, Env: env})
	a, err := host.NewInProcess(ctx, ws, def, bridge, bridge.Close)
	if err != nil {
		// The agent may have been updated to v2 since.
		speaksV1.Delete(key)
		_ = bridge.Close()
		return nil, err
	}
	speaksV1.Store(key, true)
	return a, nil
}

// speaksV1 has the commands of the agents that answered with ACP v1.
var speaksV1 sync.Map

// inProcess registers an agent whose adapter runs in this process. Each of
// them reads its agent's own store, which holds the sessions of every folder.
func inProcess(id, name string, start func(context.Context, string, []string) (inProcessAgent, error)) Registration {
	def := code.AgentDef{Name: id, AllFolders: true}
	return Registration{
		ID: id, Name: name, AllFolders: def.AllFolders,
		Constructor: func(ctx context.Context, ws *code.Workspace) (code.Agent, error) {
			if !hostenv.CanExecute(ws.System()) {
				return nil, errors.ErrUnsupported
			}
			srv, err := start(ctx, ws.RootPath, external.MergeEnv(nil, nil))
			if err != nil {
				return nil, err
			}
			a, err := host.NewInProcess(ctx, ws, def, srv, srv.Close)
			if err != nil {
				_ = srv.Close()
				return nil, err
			}
			return a, nil
		},
	}
}

func detected() []Registration {
	var out []Registration

	if _, ok := external.Find(claudecli.BinPath()); ok {
		out = append(out, inProcess("claude", "Claude", func(_ context.Context, dir string, env []string) (inProcessAgent, error) {
			return claude.New(nativeClaudeOptions(dir, env)), nil
		}))
	}

	if _, ok := external.Find(codexcli.BinPath()); ok {
		out = append(out, inProcess("codex", "Codex", func(ctx context.Context, dir string, env []string) (inProcessAgent, error) {
			srv, err := codex.Spawn(ctx, nativeCodexOptions(dir, env))
			if err != nil {
				return nil, fmt.Errorf("codex spawn: %w", err)
			}
			return srv, nil
		}))
	}

	if path, ok := external.Find(agycli.BinPath()); ok {
		out = append(out, inProcess("agy", "Antigravity", func(_ context.Context, dir string, env []string) (inProcessAgent, error) {
			return agy.New(agy.Options{Path: path, Dir: dir, Env: env}), nil
		}))
	}

	if path, ok := external.Find(external.LookupPath("copilot", "copilot")); ok {
		out = append(out, inProcess("copilot", "Copilot", func(_ context.Context, dir string, env []string) (inProcessAgent, error) {
			return copilot.New(nativeCopilotOptions(path, dir, env)), nil
		}))
	}

	if path, ok := external.Find(external.LookupPath("opencode", "opencode")); ok {
		def := code.AgentDef{Name: "opencode", Command: path, Args: []string{"acp"}, Env: opencode.ACPEnv()}
		out = append(out, Registration{
			ID: def.Name, Name: def.Name,
			Constructor: func(ctx context.Context, ws *code.Workspace) (code.Agent, error) {
				return newExternal(ctx, ws, def)
			},
		})
	}

	if _, ok := external.Find(picli.BinPath()); ok {
		out = append(out, inProcess("pi", "Pi", func(_ context.Context, _ string, env []string) (inProcessAgent, error) {
			return pi.New(nativePiOptions(env)), nil
		}))
	}

	return out
}

func configured() ([]Registration, error) {
	defs, err := code.LoadAgents()
	if err != nil {
		return nil, err
	}
	out := make([]Registration, 0, len(defs))
	for _, def := range defs {
		id := ID(def.Name)
		if id == code.BuiltinAgentName {
			continue
		}
		name := def.Name
		def.Name = id
		out = append(out, Registration{
			ID: id, Name: name, AllFolders: def.AllFolders,
			Constructor: func(ctx context.Context, ws *code.Workspace) (code.Agent, error) {
				return newExternal(ctx, ws, def)
			},
		})
	}
	return out, nil
}

// Available merges automatically detected agents with agents.json entries.
// An explicitly configured entry replaces a detected entry with the same ID.
func Available() ([]Registration, error) {
	out := detected()
	index := make(map[string]int, len(out))
	for i, r := range out {
		index[r.ID] = i
	}
	configured, err := configured()
	if err != nil {
		return nil, err
	}
	for _, r := range configured {
		if i, ok := index[r.ID]; ok {
			out[i] = r
			continue
		}
		index[r.ID] = len(out)
		out = append(out, r)
	}
	return out, nil
}

func names(registrations []Registration) []string {
	names := []string{code.BuiltinAgentName}
	for _, r := range registrations {
		names = append(names, r.ID)
	}
	return names
}

// ListsAllFolders reports whether an agent, once it runs anywhere, lists the
// sessions of every folder.
func ListsAllFolders(name string) bool {
	name = ID(name)
	available, err := Available()
	if err != nil {
		return false
	}
	for _, r := range available {
		if r.ID == name {
			return r.AllFolders
		}
	}
	return false
}

// NewExternal constructs a detected/configured ACP agent. Hosts construct the
// built-in code agent directly and own its provider resources.
func NewExternal(ctx context.Context, ws *code.Workspace, name string) (code.Agent, error) {
	if !hostenv.CanExecute(ws.System()) {
		return nil, errors.ErrUnsupported
	}
	name = ID(name)

	available, err := Available()
	if err != nil {
		return nil, err
	}
	for _, r := range available {
		if r.ID == name {
			return r.Constructor(ctx, ws)
		}
	}
	return nil, fmt.Errorf("unknown agent %q (available: %s)", name, strings.Join(names(available), ", "))
}
