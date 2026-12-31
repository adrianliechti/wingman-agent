package code

import (
	"context"
	"errors"
	"iter"
	"time"

	"github.com/adrianliechti/wingman-agent/pkg/harness"
	"github.com/adrianliechti/wingman-agent/pkg/harness/tool"
	"github.com/adrianliechti/wingman-agent/pkg/model"
)

// ErrSessionNotFound reports a session its agent does not have: never saved,
// or removed since.
var ErrSessionNotFound = errors.New("session not found")

type SessionInfo struct {
	ID        string
	Title     string
	UpdatedAt time.Time
	// Dir is the session's working directory, when its agent tells it.
	Dir string
}

// AllSessionsLister lists the sessions of every folder an agent keeps, each
// with its directory, as its CLI's resume list does.
type AllSessionsLister interface {
	// ListsAllSessions reports whether the agent keeps one list for every
	// folder. One that does not may answer with its own folder's sessions, or
	// with none, so its sessions are listed folder by folder instead.
	ListsAllSessions() bool
	ListAllSessions(ctx context.Context) ([]SessionInfo, error)
}

type Mode struct {
	ID          string
	Name        string
	Description string
}

const (
	AgentModeID      = "agent"
	PlanModeID       = "plan"
	UnattendedModeID = "unattended"
)

func UnattendedMode() Mode {
	return Mode{
		ID:          UnattendedModeID,
		Name:        "Unattended",
		Description: "Run every action without review and continue without questions.",
	}
}

// UnattendedElicitation resolves questions without UI. Defaults win, followed
// by the first (recommended) option; required free-text questions are declined
// rather than answered with fabricated input.
func UnattendedElicitation(req tool.ElicitRequest) tool.ElicitResult {
	content := map[string]any{}
	for _, field := range req.Fields {
		if field.CustomAnswerFor != "" {
			continue
		}
		switch {
		case field.Default != nil:
			content[field.Name] = field.Default
		case len(field.Enum) > 0 && field.Multiple:
			content[field.Name] = []string{field.Enum[0]}
		case len(field.Enum) > 0:
			content[field.Name] = field.Enum[0]
		case field.Type == "boolean":
			content[field.Name] = true
		case field.Required:
			return tool.ElicitResult{Action: tool.ElicitDecline}
		}
	}
	return tool.ElicitResult{Action: tool.ElicitAccept, Content: content}
}

type Command struct {
	Name        string
	Description string
	InputHint   string
}

type Agent interface {
	Name() string

	Workspace() *Workspace

	Models(sessionID string) (available []model.Model, current string)

	SetModel(ctx context.Context, sessionID, id string) error

	Effort(sessionID string) (current string, options []string)

	SetEffort(ctx context.Context, sessionID, value string) error

	Modes(sessionID string) (available []Mode, current string)

	SetMode(ctx context.Context, sessionID, modeID string) error

	ListSessions(ctx context.Context) ([]SessionInfo, error)

	NewSession(ctx context.Context) (string, error)

	LoadSession(ctx context.Context, id string) error

	DeleteSession(ctx context.Context, id string) error

	Messages(sessionID string) []harness.Message

	Usage(sessionID string) harness.Usage

	// Send starts one turn and returns its event stream. Immediate validation
	// and busy-session failures are returned directly; errors that happen after
	// the turn starts are yielded by the stream. Send never queues implicitly.
	// Once Send returns successfully, the agent owns input and callers may reuse
	// or mutate their slice.
	Send(ctx context.Context, sessionID string, input []harness.Content) (iter.Seq2[harness.Message, error], error)

	Cancel(sessionID string)

	Close() error
}

// LoginMethod is a way to log in that an agent carries out itself.
type LoginMethod struct {
	ID   string `json:"id"`
	Name string `json:"name"`
}

// LoginError is a request an agent refused because the user has not logged in
// to it. Methods are the logins a LoginAgent can start.
type LoginError struct {
	Message string
	Methods []LoginMethod
	Err     error
}

func (e *LoginError) Error() string { return e.Message }
func (e *LoginError) Unwrap() error { return e.Err }

// LoginAgent has a login of its own. Login returns when the user has finished
// it, which can take minutes.
type LoginAgent interface {
	Login(ctx context.Context, methodID string) error
	// MissingLogin returns the logins to offer a user who is signed out. It
	// returns none if there is a login or the agent cannot tell. A login that
	// has expired can pass for one here, and fail the next turn.
	MissingLogin(ctx context.Context) ([]LoginMethod, error)
}

// Compactor checkpoints a session's context on demand; focus guides what the summary keeps.
type Compactor interface {
	Compact(ctx context.Context, sessionID, focus string) (harness.CompactResult, error)
}

// HostToolAgent runs tools for a session that its host executes, such as those
// of a connected client. The agent asks for them when a turn starts. The
// built-in agent replaces its own tools of the same name. An external agent
// receives a separate MCP server.
type HostToolAgent interface {
	SetHostTools(sessionID string, tools func() []tool.Tool) error
}

// HostToolBridge needs advance notice that the host can share tools. Some
// agents discover their MCP servers before the first chat is attached.
type HostToolBridge interface {
	HostToolAgent
	EnableHostTools()
	HostToolsEnabled(sessionID string) bool
}

// HostToolCallPrefix distinguishes calls made by a host tool bridge from
// similarly named tools run by the external agent itself.
const HostToolCallPrefix = "wingman-host-"

// HostContextAgent refreshes chat-local host state at model request boundaries.
type HostContextAgent interface {
	SetHostContext(sessionID string, current func() string) error
}

// UnattendedAgent exposes an interaction policy independent of Agent/Plan mode.
// Adapters that only expose provider-defined modes may omit this interface.
type UnattendedAgent interface {
	Unattended(sessionID string) bool
	SetUnattended(ctx context.Context, sessionID string, enabled bool) error
}

var (
	ErrTurnInProgress = harness.ErrTurnInProgress
	ErrEmptyInput     = harness.ErrEmptyInput
)

// SessionForker copies an idle session into a new loaded one and returns its ID.
type SessionForker interface {
	ForkSession(ctx context.Context, id, title string) (string, error)
}

// SessionTurnForker forks a session through the turn of one of its inputs.
type SessionTurnForker interface {
	ForkSessionThrough(ctx context.Context, id, inputID, title string) (string, error)
}

// SessionTruncator drops the history of an idle session after the turn of one
// of its inputs, or all of it when inputID is empty.
type SessionTruncator interface {
	TruncateSession(ctx context.Context, id, inputID string) error
}

type SessionLoadStreamer interface {
	LoadSessionStream(ctx context.Context, id string) iter.Seq2[[]harness.Message, error]
}

// HistorySnapshot is an atomic view of a session's retained messages. Revision
// changes only when existing history is rewritten (for example by compaction),
// not when messages are appended normally.
type HistorySnapshot struct {
	Messages []harness.Message
	Revision uint64
}

// HistorySnapshotProvider lets UIs distinguish an append from a history
// rewrite. Agents without rewrite behavior may continue to expose Messages.
type HistorySnapshotProvider interface {
	HistorySnapshot(sessionID string) HistorySnapshot
}

// HistoryVersion is a cheap discriminator for retained history. Revision
// changes on rewrites; MessageCount changes on ordinary appends.
type HistoryVersion struct {
	Revision     uint64
	MessageCount int
}

// HistoryVersionProvider lets polling UIs avoid cloning a complete history
// snapshot when neither its length nor rewrite revision changed.
type HistoryVersionProvider interface {
	HistoryVersion(sessionID string) HistoryVersion
}

// CommandProvider exposes agent-defined slash commands for clients that can
// present command discovery alongside their own local commands.
type CommandProvider interface {
	Commands(sessionID string) []Command
}

// SessionUpdateSource reports backend metadata updates that can arrive outside
// a Send stream (ACP configuration, commands, title, modes and usage).
// The callback runs after releasing adapter locks.
type SessionUpdateSource interface {
	SetSessionUpdateHandler(func(sessionID string))
}
