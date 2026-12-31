package agents

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"os/exec"
	"strings"
	"sync"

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

// OpenCode takes a final set of permission rules from OPENCODE_PERMISSION.
// The last matching rule wins. Keep the order of other rules, including
// wildcard and path rules, when replacing the built-in browser rule.
func nativeOpenCodeEnv(permissions string) map[string]string {
	var rules []string
	if permissions != "" {
		dec := json.NewDecoder(strings.NewReader(permissions))
		if first, err := dec.Token(); err != nil || first != json.Delim('{') || !json.Valid([]byte(permissions)) {
			return nil // leave unrecognized settings to the CLI
		}
		for dec.More() {
			key, _ := dec.Token()
			var value json.RawMessage
			_ = dec.Decode(&value)
			if key != "browser" {
				name, _ := json.Marshal(key)
				rules = append(rules, string(name)+":"+string(value))
			}
		}
	}
	rules = append(rules, `"browser":"deny"`)
	return map[string]string{"OPENCODE_PERMISSION": "{" + strings.Join(rules, ",") + "}"}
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
	env := os.Environ()
	for name, value := range def.Env {
		env = append(env, name+"="+value)
	}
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
func inProcess(id, name string, start func(context.Context, *code.Workspace) (inProcessAgent, error)) Registration {
	def := code.AgentDef{Name: id, AllFolders: true}
	return Registration{
		ID: id, Name: name, AllFolders: def.AllFolders,
		Constructor: func(ctx context.Context, ws *code.Workspace) (code.Agent, error) {
			srv, err := start(ctx, ws)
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

	if _, err := exec.LookPath(claudecli.BinPath()); err == nil {
		out = append(out, inProcess("claude", "Claude", func(_ context.Context, ws *code.Workspace) (inProcessAgent, error) {
			return claude.New(nativeClaudeOptions(ws.RootPath, os.Environ())), nil
		}))
	}

	if _, err := exec.LookPath(codexcli.BinPath()); err == nil {
		out = append(out, inProcess("codex", "Codex", func(ctx context.Context, ws *code.Workspace) (inProcessAgent, error) {
			srv, err := codex.Spawn(ctx, nativeCodexOptions(ws.RootPath, os.Environ()))
			if err != nil {
				return nil, fmt.Errorf("codex spawn: %w", err)
			}
			return srv, nil
		}))
	}

	if path, err := exec.LookPath(agycli.BinPath()); err == nil {
		out = append(out, inProcess("agy", "Antigravity", func(_ context.Context, ws *code.Workspace) (inProcessAgent, error) {
			return agy.New(agy.Options{Path: path, Dir: ws.RootPath, Env: os.Environ()}), nil
		}))
	}

	if path, err := exec.LookPath(external.LookupPath("copilot", "copilot")); err == nil {
		out = append(out, inProcess("copilot", "Copilot", func(_ context.Context, ws *code.Workspace) (inProcessAgent, error) {
			return copilot.New(nativeCopilotOptions(path, ws.RootPath, os.Environ())), nil
		}))
	}

	for _, def := range []code.AgentDef{
		{Name: "opencode", Command: external.LookupPath("opencode", "opencode"), Args: []string{"acp"}, Env: nativeOpenCodeEnv(os.Getenv("OPENCODE_PERMISSION"))},
	} {
		path, err := exec.LookPath(def.Command)
		if err != nil {
			continue
		}
		def.Command = path
		name := def.Name
		out = append(out, Registration{
			ID: ID(name), Name: name, AllFolders: def.AllFolders,
			Constructor: func(ctx context.Context, ws *code.Workspace) (code.Agent, error) {
				return newExternal(ctx, ws, def)
			},
		})
	}

	if _, err := exec.LookPath(picli.BinPath()); err == nil {
		out = append(out, inProcess("pi", "Pi", func(context.Context, *code.Workspace) (inProcessAgent, error) {
			return pi.New(nativePiOptions(os.Environ())), nil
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
