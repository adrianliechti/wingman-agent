package claude

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"os/exec"
	"slices"
	"strings"
	"time"

	"github.com/adrianliechti/wingman-agent/internal/process"
	"github.com/adrianliechti/wingman-agent/pkg/acp"
)

func (a *Agent) fetchModels(ctx context.Context) ([]ModelEntry, []acp.AvailableCommand, error) {
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()

	args := append(withoutHooks(a.args),
		"--output-format", "stream-json",
		"--input-format", "stream-json",
		"--verbose", "--no-session-persistence", "--strict-mcp-config",
	)
	cmd := exec.CommandContext(ctx, a.path, args...)
	process.Hide(cmd)
	cmd.Dir = a.defaultCwd
	if a.env != nil {
		cmd.Env = a.env
	}
	cmd.Stderr = a.stderr
	stdin, err := cmd.StdinPipe()
	if err != nil {
		return nil, nil, fmt.Errorf("stdin pipe: %w", err)
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		_ = stdin.Close()
		return nil, nil, fmt.Errorf("stdout pipe: %w", err)
	}
	if err := cmd.Start(); err != nil {
		_ = stdin.Close()
		return nil, nil, fmt.Errorf("start claude: %w", err)
	}

	defer func() {
		_ = stdin.Close()
		_ = cmd.Wait()
	}()

	const reqID = "wingman-init"
	req := initControlRequest{Type: "control_request", RequestID: reqID}
	req.Request.Subtype = "initialize"
	b, err := json.Marshal(req)
	if err != nil {
		return nil, nil, err
	}
	if _, err := stdin.Write(append(b, '\n')); err != nil {
		return nil, nil, fmt.Errorf("write initialize: %w", err)
	}

	scanner := bufio.NewScanner(stdout)
	scanner.Buffer(make([]byte, 0, 64*1024), 4*1024*1024)
	for scanner.Scan() {
		line := scanner.Bytes()
		if len(line) == 0 {
			continue
		}
		var resp initControlResponse
		if json.Unmarshal(line, &resp) != nil {
			continue
		}
		if resp.Type != "control_response" || resp.Response.RequestID != reqID {
			continue
		}
		if resp.Response.Subtype != "success" {
			return nil, nil, fmt.Errorf("claude initialize failed: %s", resp.Response.Subtype)
		}
		init := resp.Response.Response
		models := modelsFromCLI(init.Models)
		for i := range models {
			models[i].FastModeEnabled = init.FastModeState == "on" || init.FastModeState == "cooldown"
		}
		return gatewayPicker(models, a.args), commandsFromCLI(init.Commands), nil
	}
	if err := scanner.Err(); err != nil {
		return nil, nil, fmt.Errorf("read claude init: %w", err)
	}
	return nil, nil, fmt.Errorf("claude closed without an initialize response")
}

// withoutHooks keeps the user's session hooks from running in a process that
// only reads the catalog. The CLI uses one --settings value, so change that.
func withoutHooks(args []string) []string {
	args = slices.Clone(args)
	i := slices.Index(args, "--settings") + 1
	if i == 0 {
		return append(args, "--settings", `{"disableAllHooks":true}`)
	}
	var settings map[string]any
	if i < len(args) && json.Unmarshal([]byte(args[i]), &settings) == nil && settings != nil {
		settings["disableAllHooks"] = true
		b, _ := json.Marshal(settings)
		args[i] = string(b)
	}
	return args
}

// The CLI's picker can omit gateway IDs with a provider prefix even when
// it accepts them via --model. Wingman's managed policy is the exact
// gateway catalog. Keep the CLI's aliases and capabilities where known.
func gatewayPicker(models []ModelEntry, args []string) []ModelEntry {
	i := slices.Index(args, "--managed-settings")
	var policy struct {
		AvailableModels []string `json:"availableModels"`
		Match           string   `json:"availableModelsMatch"`
		Providers       []string `json:"allowedProviders"`
	}
	if i < 0 || i+1 >= len(args) || json.Unmarshal([]byte(args[i+1]), &policy) != nil ||
		policy.Match != "exact" || !slices.Equal(policy.Providers, []string{"customEndpoint"}) || len(policy.AvailableModels) == 0 {
		return models
	}
	allowed := make(map[string]bool, len(policy.AvailableModels))
	for _, id := range policy.AvailableModels {
		if id != "" && !strings.HasPrefix(id, "-") && !strings.ContainsRune(id, '\x00') {
			allowed[id] = true
		}
	}
	var out []ModelEntry
	seen := make(map[string]bool)
	for _, m := range models {
		if m.ResolvedModel == "" && allowed[m.ID] {
			m.ResolvedModel = m.ID
		}
		if allowed[m.ResolvedModel] {
			out = append(out, m)
			seen[m.ResolvedModel] = true
			seen[m.ID] = true
		}
	}
	for _, id := range policy.AvailableModels {
		if allowed[id] && !seen[id] {
			out = append(out, ModelEntry{ID: id, Name: id, ResolvedModel: id})
			seen[id] = true
		}
	}
	return out
}

func modelsFromCLI(list []cliModel) []ModelEntry {
	out := make([]ModelEntry, 0, len(list))
	seen := make(map[string]bool)
	for _, m := range list {
		if m.Value == "" || seen[m.Value] {
			continue
		}
		seen[m.Value] = true
		name := m.DisplayName
		if name == "" {
			name = m.Value
		}
		var efforts []string
		if m.SupportsEffort {
			efforts = m.SupportedEffortLevels
		}
		out = append(out, ModelEntry{
			ID:               m.Value,
			Name:             name,
			Description:      m.Description,
			ResolvedModel:    m.ResolvedModel,
			EffortLevels:     efforts,
			SupportsFastMode: m.SupportsFastMode,
		})
	}
	return out
}

var hiddenCommands = map[string]bool{
	"clear": true, "cost": true, "keybindings-help": true, "login": true,
	"logout": true, "output-style:new": true, "release-notes": true, "todos": true,
}

func commandsFromCLI(list []cliCommand) []acp.AvailableCommand {
	out := make([]acp.AvailableCommand, 0, len(list))
	for _, c := range list {
		if c.Name == "" || hiddenCommands[c.Name] {
			continue
		}
		cmd := acp.AvailableCommand{Name: c.Name, Description: c.Description}
		if c.ArgumentHint != "" {
			cmd.Input = &acp.AvailableCommandInput{Text: &acp.TextCommandInput{Hint: c.ArgumentHint}}
		}
		out = append(out, cmd)
	}
	return out
}

type initControlRequest struct {
	Type      string `json:"type"`
	RequestID string `json:"request_id"`
	Request   struct {
		Subtype string `json:"subtype"`
	} `json:"request"`
}

type initControlResponse struct {
	Type     string `json:"type"`
	Response struct {
		Subtype   string `json:"subtype"`
		RequestID string `json:"request_id"`
		Response  struct {
			FastModeState string       `json:"fast_mode_state"`
			Models        []cliModel   `json:"models"`
			Commands      []cliCommand `json:"commands"`
		} `json:"response"`
	} `json:"response"`
}

type cliCommand struct {
	Name         string `json:"name"`
	Description  string `json:"description"`
	ArgumentHint string `json:"argumentHint"`
}

type cliModel struct {
	Value                 string   `json:"value"`
	DisplayName           string   `json:"displayName"`
	Description           string   `json:"description"`
	ResolvedModel         string   `json:"resolvedModel"`
	SupportsFastMode      bool     `json:"supportsFastMode"`
	SupportsEffort        bool     `json:"supportsEffort"`
	SupportedEffortLevels []string `json:"supportedEffortLevels"`
}
