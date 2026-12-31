package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"
	"unicode"

	"github.com/adrianliechti/go-cli"
	"github.com/adrianliechti/wingman-agent/pkg/code"
	"github.com/adrianliechti/wingman-agent/pkg/code/remote"
	"github.com/adrianliechti/wingman-agent/pkg/harness"
	"github.com/adrianliechti/wingman-agent/pkg/harness/tool"
	"github.com/google/jsonschema-go/jsonschema"
	"golang.org/x/term"
)

const maxScriptStdinBytes = 10 << 20

type scriptOptions struct {
	Agent     string
	Prompt    string
	SessionID string
	Model     string
	Effort    string
	WorkDir   string
	Schema    string
	JSON      bool
	Debug     bool
	Ephemeral bool
	Resume    bool
	Worktree  string
	// Context is a note for the model that is not part of the prompt.
	Context string
}

// stdinNoticeDelay is how long exec reads stdin before saying that it does.
const stdinNoticeDelay = 2 * time.Second

// scriptRunNote corrects what tools promise in a session that goes on.
const scriptRunNote = "This run ends with your final message, and no notification reaches you in it: neither from background agents and commands nor from notify_on or schedules. Collect the results the task needs with agent_wait and exec_session before you finish. Commands and agents that still run then are stopped."

func execCommand() *cli.Command {
	return &cli.Command{
		Name:        "exec",
		Aliases:     []string{"e"},
		Usage:       "Run a prompt without the terminal UI",
		Description: "Pipe context on stdin or use - to read the entire prompt from stdin.",
		ArgsUsage:   "[PROMPT]",
		// A positional "help" is a prompt. The --help flag still shows usage.
		HideHelpCommand: true,
		Flags: []cli.Flag{
			cli.StringFlag{Name: "agent", Aliases: []string{"a"}, Value: code.BuiltinAgentName, Usage: agentUsage},
			cli.StringFlag{Name: "cd", Aliases: []string{"C"}, Usage: "Use `PATH` as the workspace root"},
			cli.StringFlag{Name: "worktree", Aliases: []string{"w"}, Usage: worktreeUsage},
			cli.StringFlag{Name: "model", Aliases: []string{"m"}, Usage: "Override the `MODEL` for this session"},
			cli.StringFlag{Name: "effort", Usage: "Override the reasoning effort `LEVEL`"},
			cli.StringFlag{Name: "schema", Usage: "Require a response matching the JSON Schema at `PATH`"},
			cli.BoolFlag{Name: "json", Usage: "Return the final response as a JSON object"},
			cli.BoolFlag{Name: "debug", Usage: "Print reasoning and tool details to stderr"},
			cli.BoolFlag{Name: "ephemeral", ActionOnly: true, Usage: "Delete the new session after the run"},
		},
		Commands: []*cli.Command{{
			Name:      "resume",
			Usage:     "Resume a session by ID or use --last for the latest session",
			ArgsUsage: "(SESSION_ID | --last) [PROMPT]",
			Flags:     []cli.Flag{cli.BoolFlag{Name: "last", Usage: "Resume the latest session"}},
			Action:    runExec,
		}},
		Action: runExec,
	}
}

func scriptOptionsFrom(cmd *cli.Command) (scriptOptions, error) {
	opts := scriptOptions{
		Agent:     strings.TrimSpace(cmd.String("agent")),
		Model:     cmd.String("model"),
		Effort:    cmd.String("effort"),
		WorkDir:   cmd.String("cd"),
		Worktree:  cmd.String("worktree"),
		Schema:    cmd.String("schema"),
		JSON:      cmd.Bool("json"),
		Debug:     cmd.Bool("debug"),
		Ephemeral: cmd.Bool("ephemeral"),
		Resume:    cmd.Name == "resume",
	}
	args := cmd.Args()
	if opts.Resume {
		switch {
		case cmd.Bool("last"):
			opts.SessionID = "latest"
		case !args.Present():
			return scriptOptions{}, errors.New("exec resume requires a session ID or --last")
		default:
			opts.SessionID, args = args.First(), args[1:]
		}
	}
	if len(args) > 1 {
		return scriptOptions{}, fmt.Errorf("%s accepts at most one prompt argument", cmd.FullName())
	}
	opts.Prompt = args.First()

	if opts.Agent == "" {
		return scriptOptions{}, errors.New("agent name cannot be empty")
	}
	return opts, nil
}

func runExec(ctx context.Context, cmd *cli.Command) (err error) {
	opts, err := scriptOptionsFrom(cmd)
	if err != nil {
		return err
	}
	readStdin := true
	if f, ok := cmd.Reader.(*os.File); ok {
		info, statErr := f.Stat()
		readStdin = statErr == nil && info.Mode()&os.ModeCharDevice == 0
	}
	// A pipe a parent process left open never ends. Say what the wait is for.
	waiting := time.AfterFunc(stdinNoticeDelay, func() {
		if readStdin {
			fmt.Fprintln(cmd.ErrWriter, "wingman exec: reading stdin until it closes; redirect it from /dev/null if nothing is piped in")
		}
	})
	prompt, err := scriptPrompt(opts.Prompt, cmd.Reader, readStdin, opts.Resume)
	waiting.Stop()
	if err != nil {
		return err
	}
	if opts.Prompt == "" || opts.Prompt == "-" {
		opts.Prompt = prompt
	}

	wd := opts.WorkDir
	if wd == "" {
		wd, err = os.Getwd()
	} else {
		wd, err = filepath.Abs(wd)
	}
	if err != nil {
		return err
	}
	wd, leave, err := enterWorktree(ctx, wd, opts.Worktree, cmd.ErrWriter)
	if err != nil {
		return err
	}
	defer leave("")
	opts.WorkDir = wd
	if _, ok := parseRemoteName(opts.Agent); ok && (cmd.String("cd") != "" || opts.Worktree != "") {
		return errors.New("--cd and --worktree are for this device; use --agent NAME@DEVICE:FOLDER")
	}
	host, err := newAgentHost(ctx, wd, opts.Agent, opts.SessionID, false)
	if err != nil {
		return err
	}
	defer func() { err = errors.Join(err, host.Close()) }()

	if host.builtin {
		note, err := connectMCP(ctx, host.workspace, cmd.ErrWriter)
		if err != nil {
			return err
		}
		opts.Context = strings.TrimSpace(scriptRunNote + "\n\n" + note)
	}
	return executeScript(ctx, host.agent, opts, prompt, cmd.Writer, cmd.ErrWriter)
}

// connectMCP connects the workspace's MCP servers before the run: a script
// has no startup phase in which they would connect, and one that appears
// later is too late for it. A server that fails does not stop the run. The
// person is told on errOut and the model through the returned note, so
// neither counts on its tools. The error is the context's.
func connectMCP(ctx context.Context, ws *code.Workspace, errOut io.Writer) (string, error) {
	if ws == nil || ws.MCP == nil {
		return "", nil
	}
	err := ws.InitMCP(ctx)
	if ctxErr := ctx.Err(); ctxErr != nil {
		return "", ctxErr
	}
	if err == nil {
		return "", nil
	}
	fmt.Fprintln(errOut, "warning: some MCP servers are unavailable:")
	for _, line := range strings.Split(err.Error(), "\n") {
		fmt.Fprintln(errOut, "  "+line)
	}
	approvals := len(ws.MCP.TrustRequired) > 0
	if approvals {
		fmt.Fprintln(errOut, "  A project's MCP servers are approved by opening the project in wingman once.")
		// The agent retries these each turn and tells the model itself.
		return "", nil
	}
	return "Some MCP servers are unavailable: " + err.Error(), nil
}

func scriptPrompt(prompt string, stdin io.Reader, readStdin, allowEmpty bool) (string, error) {
	if !readStdin {
		switch {
		case prompt == "-":
			return "", errors.New("cannot read prompt from stdin: stdin is a terminal")
		case prompt == "" && allowEmpty:
			return "Continue.", nil
		case prompt == "":
			return "", errors.New("prompt is empty")
		default:
			return prompt, nil
		}
	}

	limited := io.LimitReader(stdin, maxScriptStdinBytes+1)
	data, err := io.ReadAll(limited)
	if err != nil {
		return "", fmt.Errorf("read stdin: %w", err)
	}
	if len(data) > maxScriptStdinBytes {
		return "", fmt.Errorf("stdin exceeds the %d MiB limit", maxScriptStdinBytes>>20)
	}

	piped := strings.TrimRight(string(data), "\r\n")
	if prompt == "-" {
		prompt = ""
	}
	switch {
	case piped == "" && prompt == "" && allowEmpty:
		return "Continue.", nil
	case piped == "" && prompt == "":
		return "", errors.New("prompt and stdin are empty")
	case piped == "":
		return prompt, nil
	case prompt == "":
		return piped, nil
	default:
		// Piped data is context; the positional prompt remains the final
		// instruction, matching normal shell pipeline usage.
		return piped + "\n\n" + prompt, nil
	}
}

func executeScript(ctx context.Context, a code.Agent, opts scriptOptions, prompt string, out, errOut io.Writer) (retErr error) {
	outputSchema, err := loadScriptOutputSchema(opts.Schema, opts.WorkDir)
	if err != nil {
		return err
	}

	sessionID := opts.SessionID
	if sessionID == "latest" {
		sessions, err := a.ListSessions(ctx)
		if err != nil {
			return fmt.Errorf("list sessions: %w", err)
		}
		sessionID = latestSessionID(sessions)
		if sessionID == "" {
			return errors.New("no previous session to resume")
		}
	}

	created := sessionID == ""
	if created {
		var err error
		sessionID, err = a.NewSession(ctx)
		if err != nil {
			return fmt.Errorf("create session: %w", err)
		}
	} else if err := a.LoadSession(ctx, sessionID); err != nil {
		return fmt.Errorf("load session %s: %w", sessionID, err)
	}
	if created && opts.Ephemeral {
		defer func() {
			if err := a.DeleteSession(context.WithoutCancel(ctx), sessionID); err != nil {
				retErr = errors.Join(retErr, fmt.Errorf("delete ephemeral session: %w", err))
			}
		}()
	} else if saver, ok := a.(sessionSaver); ok {
		defer func() {
			if err := saver.Save(sessionID); err != nil {
				retErr = errors.Join(retErr, fmt.Errorf("save session: %w", err))
			}
		}()
	}

	if opts.Model != "" {
		if err := a.SetModel(ctx, sessionID, opts.Model); err != nil {
			return fmt.Errorf("set model %q: %w", opts.Model, err)
		}
	}
	if opts.Effort != "" {
		if err := a.SetEffort(ctx, sessionID, opts.Effort); err != nil {
			return fmt.Errorf("set effort %q: %w", opts.Effort, err)
		}
	}
	if err := setScriptMode(ctx, a, sessionID, code.UnattendedModeID); err != nil {
		return err
	}

	input := []harness.Content{{Text: prompt}}
	// Another computer knows its own skills.
	if _, ok := a.(*remote.Agent); !ok && !code.IsAgentCommand(a, sessionID, opts.Prompt) {
		input, _, err = a.Workspace().ExpandSkills(opts.Prompt, input)
		if err != nil {
			return err
		}
	}

	if opts.Context != "" {
		input = append(input, harness.Content{Text: opts.Context, Hidden: true})
	}

	reporter := newScriptReporter(opts.Debug, errOut)
	send := func(turnInput []harness.Content, schema map[string]any) error {
		streamCtx := code.WithSessionID(ctx, sessionID)
		if schema != nil {
			streamCtx = harness.WithOutputSchema(streamCtx, schema)
		}
		streamCtx = harness.WithStreamEventHandlers(streamCtx, harness.StreamEventHandlers{
			Reset:  reporter.reset,
			Commit: reporter.commit,
		})
		stream, err := a.Send(streamCtx, sessionID, turnInput)
		if err != nil {
			return fmt.Errorf("send prompt: %w", err)
		}
		if stream == nil {
			return errors.New("agent returned a nil turn stream")
		}
		for message, streamErr := range stream {
			if streamErr != nil {
				return streamErr
			}
			reporter.add(message)
			if reporter.err != nil {
				return reporter.err
			}
		}
		return nil
	}
	if err := send(input, nil); err != nil {
		return reporter.fail(err)
	}
	if opts.JSON || outputSchema != nil {
		finalize := []harness.Content{
			{Text: "Using the completed work from the previous turn, return the final result now."},
		}
		if outputSchema != nil {
			finalize = append(finalize, harness.Content{Text: outputSchema.instructions(), Hidden: true})
		} else {
			finalize = append(finalize, harness.Content{Text: jsonOutputInstructions(), Hidden: true})
		}
		schema := map[string]any{}
		if outputSchema != nil {
			schema = outputSchema.raw
		}
		if err := send(finalize, schema); err != nil {
			return reporter.fail(err)
		}
	}

	result := finalAssistantText(a.Messages(sessionID))
	if result == "" {
		result = reporter.collector.Text()
	}
	if outputSchema != nil {
		if err := outputSchema.validate(result); err != nil {
			return reporter.fail(err)
		}
	} else if opts.JSON {
		if err := validateJSONOutput(result); err != nil {
			return reporter.fail(err)
		}
	}
	if err := reporter.finish(); err != nil {
		return err
	}
	return writeScriptText(out, result)
}

type scriptOutputSchema struct {
	raw      map[string]any
	resolved *jsonschema.Resolved
	text     string
}

// sessionSaver is optional because the built-in agent exposes explicit local
// persistence, while external agents save through their own transports.
type sessionSaver interface {
	Save(string) error
}

func loadScriptOutputSchema(path, workDir string) (*scriptOutputSchema, error) {
	if path == "" {
		return nil, nil
	}
	if !filepath.IsAbs(path) && workDir != "" {
		path = filepath.Join(workDir, path)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("read output schema: %w", err)
	}
	var raw map[string]any
	if err := json.Unmarshal(data, &raw); err != nil {
		return nil, fmt.Errorf("parse output schema: %w", err)
	}
	if raw == nil {
		return nil, errors.New("parse output schema: root must be a JSON object")
	}
	var schema jsonschema.Schema
	if err := json.Unmarshal(data, &schema); err != nil {
		return nil, fmt.Errorf("parse output schema: %w", err)
	}
	resolved, err := schema.Resolve(nil)
	if err != nil {
		return nil, fmt.Errorf("resolve output schema: %w", err)
	}
	compact := &bytes.Buffer{}
	if err := json.Compact(compact, data); err != nil {
		return nil, fmt.Errorf("compact output schema: %w", err)
	}
	return &scriptOutputSchema{raw: raw, resolved: resolved, text: compact.String()}, nil
}

func (s *scriptOutputSchema) instructions() string {
	return "<output-schema>\nReturn only JSON matching this schema as the final response. " +
		"Do not wrap the JSON in a Markdown code fence.\n" + s.text + "\n</output-schema>"
}

func (s *scriptOutputSchema) validate(result string) error {
	var value any
	if err := json.Unmarshal([]byte(result), &value); err != nil {
		return fmt.Errorf("final response is not valid JSON: %w", err)
	}
	if err := s.resolved.Validate(value); err != nil {
		return fmt.Errorf("final response does not match output schema: %w", err)
	}
	return nil
}

func jsonOutputInstructions() string {
	return "<output-format>\nReturn only one valid JSON object as the final response. " +
		"Choose concise, meaningful field names and do not wrap the JSON in a Markdown code fence.\n</output-format>"
}

func validateJSONOutput(result string) error {
	var value map[string]any
	if err := json.Unmarshal([]byte(result), &value); err != nil {
		return fmt.Errorf("final response is not a valid JSON object: %w", err)
	}
	if value == nil {
		return errors.New("final response is not a valid JSON object")
	}
	return nil
}

func setScriptMode(ctx context.Context, a code.Agent, sessionID, wanted string) error {
	if policy, ok := a.(code.UnattendedAgent); ok && wanted == code.UnattendedModeID {
		if err := a.SetMode(ctx, sessionID, code.AgentModeID); err != nil {
			return err
		}
		return policy.SetUnattended(ctx, sessionID, true)
	}
	available, current := a.Modes(sessionID)
	if current == wanted {
		return nil
	}
	if !slices.ContainsFunc(available, func(mode code.Mode) bool { return mode.ID == wanted }) {
		ids := make([]string, 0, len(available))
		for _, mode := range available {
			ids = append(ids, mode.ID)
		}
		if len(ids) == 0 {
			return fmt.Errorf("agent %q does not support session modes required for non-interactive runs", a.Name())
		}
		return fmt.Errorf("agent %q does not support mode %q (available: %s)", a.Name(), wanted, strings.Join(ids, ", "))
	}
	if err := a.SetMode(ctx, sessionID, wanted); err != nil {
		return fmt.Errorf("set mode %q: %w", wanted, err)
	}
	return nil
}

type scriptReporter struct {
	debug     bool
	errOut    io.Writer
	collector scriptTextCollector
	pending   map[string]scriptToolCall
	order     []string
	started   map[string]bool
	reasoning strings.Builder
	nextID    int
	err       error
}

type scriptToolCall struct {
	name    string
	args    string
	partial bool
}

func newScriptReporter(debug bool, errOut io.Writer) *scriptReporter {
	return &scriptReporter{
		debug:   debug,
		errOut:  errOut,
		pending: map[string]scriptToolCall{},
		started: map[string]bool{},
	}
}

func (r *scriptReporter) add(message harness.Message) {
	r.collector.Add(message)
	for _, content := range message.Content {
		if content.Hidden {
			continue
		}
		if content.Reasoning != nil {
			r.reasoning.WriteString(content.Reasoning.Summary)
		}
		if content.ToolCall != nil {
			call := content.ToolCall
			id := call.ID
			if id == "" {
				id = r.itemID("tool")
			}
			if _, present := r.pending[id]; !present {
				r.pending[id] = scriptToolCall{name: call.Name, args: call.Args}
				r.order = append(r.order, id)
			}
			pending := r.pending[id]
			if call.Name != "" {
				pending.name = call.Name
			}
			if call.Args != "" {
				pending.args = call.Args
			}
			pending.partial = call.Partial
			r.pending[id] = pending
		}
		if content.ToolResult != nil {
			r.flushProgress()
			result := content.ToolResult
			if r.debug {
				r.writeToolResult(result)
			}
		}
	}
}

func (r *scriptReporter) reset() {
	r.collector.Reset()
	r.pending = map[string]scriptToolCall{}
	r.order = nil
	r.reasoning.Reset()
}

func (r *scriptReporter) commit() {
	r.collector.Commit()
	r.flushProgress()
}

func (r *scriptReporter) flushProgress() {
	if summary := strings.TrimSpace(r.reasoning.String()); summary != "" {
		if r.debug {
			_, err := fmt.Fprintln(r.errOut, summary)
			r.setErr(err)
		}
	}
	r.reasoning.Reset()
	for _, id := range r.order {
		call, present := r.pending[id]
		if !present || call.partial || r.started[id] {
			continue
		}
		r.started[id] = true
		if r.debug {
			_, err := fmt.Fprintf(r.errOut, "→ %s\n", scriptToolLabel(call.name, call.args))
			r.setErr(err)
			r.writeToolArgs(call.args)
			_, err = fmt.Fprintln(r.errOut)
			r.setErr(err)
		}
	}
	r.pending = map[string]scriptToolCall{}
	r.order = nil
}

func (r *scriptReporter) writeToolArgs(args string) {
	r.writeIndented(args)
}

func (r *scriptReporter) writeToolResult(result *harness.ToolResult) {
	_, err := fmt.Fprintf(r.errOut, "✓ %s\n", scriptToolLabel(result.Name, result.Args))
	r.setErr(err)
	r.writeIndented(result.Content.Text())
	_, err = fmt.Fprintln(r.errOut)
	r.setErr(err)
}

func (r *scriptReporter) writeIndented(text string) {
	text = strings.TrimRight(text, "\r\n")
	if strings.TrimSpace(text) == "" {
		return
	}
	for line := range strings.SplitSeq(text, "\n") {
		_, err := fmt.Fprintf(r.errOut, "  %s\n", strings.TrimSuffix(line, "\r"))
		r.setErr(err)
	}
}

func scriptToolLabel(name, args string) string {
	hint := tool.ExtractHint(args, name)
	if hint == "" {
		return name
	}
	return name + " " + hint
}

func (r *scriptReporter) finish() error {
	r.commit()
	return r.err
}

func (r *scriptReporter) fail(err error) error {
	return errors.Join(err, r.err)
}

func (r *scriptReporter) setErr(err error) {
	if r.err == nil && err != nil {
		r.err = err
	}
}

func (r *scriptReporter) itemID(prefix string) string {
	r.nextID++
	return fmt.Sprintf("%s_%d", prefix, r.nextID)
}

type scriptTextCollector struct {
	accepted strings.Builder
	current  strings.Builder
}

func (c *scriptTextCollector) Add(message harness.Message) {
	if message.Role != harness.RoleAssistant {
		return
	}
	for _, content := range message.Content {
		if !content.Hidden {
			c.current.WriteString(content.AsText())
		}
	}
}

func (c *scriptTextCollector) Reset() {
	c.current.Reset()
}

func (c *scriptTextCollector) Commit() {
	c.accepted.WriteString(c.current.String())
	c.current.Reset()
}

func (c *scriptTextCollector) Text() string {
	return c.accepted.String() + c.current.String()
}

func finalAssistantText(messages []harness.Message) string {
	for _, message := range slices.Backward(messages) {
		if message.Role == harness.RoleUser && !message.Hidden {
			return ""
		}
		if message.Role != harness.RoleAssistant || message.Hidden {
			continue
		}
		var result strings.Builder
		for _, content := range message.Content {
			if !content.Hidden {
				result.WriteString(content.AsText())
			}
		}
		if result.Len() > 0 {
			return result.String()
		}
	}
	return ""
}

// withoutControls keeps an answer, or an error, from controlling the terminal.
func withoutControls(text string) string {
	return strings.Map(func(r rune) rune {
		if unicode.IsControl(r) && r != '\n' && r != '\t' {
			return -1
		}
		return r
	}, text)
}

func writeScriptText(w io.Writer, result string) error {
	if result == "" {
		return nil
	}
	if f, ok := w.(*os.File); ok && term.IsTerminal(int(f.Fd())) {
		result = withoutControls(result)
	}
	if _, err := io.WriteString(w, result); err != nil {
		return err
	}
	if !strings.HasSuffix(result, "\n") {
		_, err := io.WriteString(w, "\n")
		return err
	}
	return nil
}
