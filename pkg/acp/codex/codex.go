package codex

import (
	"context"
	"encoding/json"
	"fmt"
	"regexp"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/adrianliechti/wingman-agent/internal/acpjson"
	"github.com/adrianliechti/wingman-agent/pkg/acp"
)

type notificationHandler func(threadID, method string, params json.RawMessage)

type codexClient struct {
	rpc *rpcClient

	mu                   sync.Mutex
	handlers             map[string]*threadHandlers
	onGlobalNotification notificationHandler
	tokenTotals          map[string]tokenBreakdown
	unloading            map[string]chan struct{}

	mcpStartupVersion uint64
	mcpStartup        map[mcpStartupKey]mcpStartupState
	mcpStartupChanged chan struct{}

	workDir workingDirectory
}

type mcpStartupKey struct {
	threadID string
	name     string
}

type mcpStartupState struct {
	notified bool
	status   string
	version  uint64
}

type threadHandlers struct {
	onNotification        func(method string, params json.RawMessage)
	onExecApproval        func(context.Context, execApprovalParams) execApprovalResponse
	onFileApproval        func(context.Context, fileApprovalParams) fileApprovalResponse
	onPermissionsApproval func(context.Context, permissionsApprovalParams) permissionsApprovalResponse
	onElicitation         func(context.Context, elicitationParams) elicitationResponse
	onUserInput           func(context.Context, userInputParams) userInputResponse
}

func newCodexClient(rpc *rpcClient) *codexClient {
	c := &codexClient{
		rpc: rpc, handlers: make(map[string]*threadHandlers),
		tokenTotals: make(map[string]tokenBreakdown),
		unloading:   make(map[string]chan struct{}),
		mcpStartup:  make(map[mcpStartupKey]mcpStartupState), mcpStartupChanged: make(chan struct{}),
	}
	rpc.onNotification = c.dispatchNotification
	rpc.onRequest = c.dispatchRequest
	return c
}

func (c *codexClient) setThreadHandlers(threadID string, h *threadHandlers) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if h == nil {
		delete(c.handlers, threadID)
	} else {
		c.handlers[threadID] = h
	}
}

func (c *codexClient) removeThreadHandlers(threadID string, h *threadHandlers) {
	c.mu.Lock()
	defer c.mu.Unlock()
	// A replaced session may still be unwinding its cancelled prompt.
	if c.handlers[threadID] == h {
		delete(c.handlers, threadID)
	}
}

func (c *codexClient) setGlobalNotificationHandler(h notificationHandler) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.onGlobalNotification = h
}

func (c *codexClient) notificationHandlers(threadID string) (notificationHandler, *threadHandlers) {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.onGlobalNotification, c.handlers[threadID]
}

func (c *codexClient) handlersFor(threadID string) *threadHandlers {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.handlers[threadID]
}

func (c *codexClient) dispatchNotification(method string, params json.RawMessage) {
	if method == "mcpServer/startupStatus/updated" {
		c.recordMCPStartup(params)
	}
	var probe struct {
		ThreadID string `json:"threadId"`
	}
	_ = json.Unmarshal(params, &probe)
	if probe.ThreadID != "" && method == "thread/closed" {
		c.mu.Lock()
		if unloaded := c.unloading[probe.ThreadID]; unloaded != nil {
			delete(c.unloading, probe.ThreadID)
			close(unloaded)
		}
		delete(c.tokenTotals, probe.ThreadID)
		for key := range c.mcpStartup {
			if key.threadID == probe.ThreadID {
				delete(c.mcpStartup, key)
			}
		}
		c.mu.Unlock()
	}
	if probe.ThreadID != "" && method == "thread/tokenUsage/updated" {
		var p tokenUsageUpdate
		if json.Unmarshal(params, &p) == nil && p.TokenUsage.Total != nil {
			c.setThreadTokenTotal(probe.ThreadID, *p.TokenUsage.Total)
		}
	}

	// Account- and process-scoped notifications carry no threadId; only per-thread handlers need one.
	global, local := c.notificationHandlers(probe.ThreadID)
	if global != nil {
		global(probe.ThreadID, method, params)
	}
	if probe.ThreadID != "" && local != nil && local.onNotification != nil {
		local.onNotification(method, params)
	}
}

func (c *codexClient) recordMCPStartup(params json.RawMessage) {
	var p struct {
		ThreadID string `json:"threadId"`
		Name     string `json:"name"`
		Status   string `json:"status"`
	}
	if json.Unmarshal(params, &p) != nil || p.ThreadID == "" || p.Name == "" {
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	c.mcpStartupVersion++
	c.mcpStartup[mcpStartupKey{threadID: p.ThreadID, name: p.Name}] = mcpStartupState{status: p.Status, version: c.mcpStartupVersion}
	close(c.mcpStartupChanged)
	c.mcpStartupChanged = make(chan struct{})
}

func (c *codexClient) takeMCPFailures(threadID string, after uint64) []string {
	c.mu.Lock()
	defer c.mu.Unlock()
	var names []string
	for key, state := range c.mcpStartup {
		if key.threadID == threadID && state.version > after && state.status == "failed" && !state.notified {
			names = append(names, key.name)
			state.notified = true
			c.mcpStartup[key] = state
		}
	}
	return names
}

func (c *codexClient) currentMCPStartupVersion() uint64 {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.mcpStartupVersion
}

// awaitMCPStartup waits until every named server for this thread reports a
// terminal startup state after version, or until timeout. Startup itself
// continues regardless.
func (c *codexClient) awaitMCPStartup(ctx context.Context, threadID string, names []string, after uint64, timeout time.Duration) error {
	timer := time.NewTimer(timeout)
	defer timer.Stop()
	for {
		c.mu.Lock()
		changed := c.mcpStartupChanged
		settled := true
		for _, name := range names {
			state, ok := c.mcpStartup[mcpStartupKey{threadID: threadID, name: name}]
			if !ok || state.version <= after || (state.status != "ready" && state.status != "failed" && state.status != "cancelled") {
				settled = false
				break
			}
		}
		c.mu.Unlock()
		if settled {
			return nil
		}
		select {
		case <-changed:
		case <-timer.C:
			return nil
		case <-ctx.Done():
			return ctx.Err()
		case <-c.rpc.done:
			return c.rpc.closedError()
		}
	}
}

func (c *codexClient) dispatchRequest(ctx context.Context, method string, params json.RawMessage) (any, *rpcError) {
	switch method {
	case "item/commandExecution/requestApproval":
		var p execApprovalParams
		if err := json.Unmarshal(params, &p); err != nil {
			return nil, &rpcError{Code: -32602, Message: err.Error()}
		}
		if h := c.handlersFor(p.ThreadID); h != nil && h.onExecApproval != nil {
			return h.onExecApproval(ctx, p), nil
		}
		return execApprovalResponse{Decision: "cancel"}, nil
	case "item/fileChange/requestApproval":
		var p fileApprovalParams
		if err := json.Unmarshal(params, &p); err != nil {
			return nil, &rpcError{Code: -32602, Message: err.Error()}
		}
		if h := c.handlersFor(p.ThreadID); h != nil && h.onFileApproval != nil {
			return h.onFileApproval(ctx, p), nil
		}
		return fileApprovalResponse{Decision: "cancel"}, nil
	case "item/permissions/requestApproval":
		var p permissionsApprovalParams
		if err := json.Unmarshal(params, &p); err != nil {
			return nil, &rpcError{Code: -32602, Message: err.Error()}
		}
		if h := c.handlersFor(p.ThreadID); h != nil && h.onPermissionsApproval != nil {
			return h.onPermissionsApproval(ctx, p), nil
		}
		return rejectPermissionsResponse(), nil
	case "mcpServer/elicitation/request":
		var p elicitationParams
		if err := json.Unmarshal(params, &p); err != nil {
			return nil, &rpcError{Code: -32602, Message: err.Error()}
		}
		if h := c.handlersFor(p.ThreadID); h != nil && h.onElicitation != nil {
			return h.onElicitation(ctx, p), nil
		}
		return elicitationResponse{Action: "decline"}, nil
	case "item/tool/requestUserInput":
		var p userInputParams
		if err := json.Unmarshal(params, &p); err != nil {
			return nil, &rpcError{Code: -32602, Message: err.Error()}
		}
		if h := c.handlersFor(p.ThreadID); h != nil && h.onUserInput != nil {
			return h.onUserInput(ctx, p), nil
		}
		return emptyUserInputResponse(), nil
	}
	return nil, &rpcError{Code: -32601, Message: "method not found: " + method}
}

type clientInfo struct {
	Name    string `json:"name"`
	Title   string `json:"title,omitempty"`
	Version string `json:"version"`
}

type initializeParams struct {
	ClientInfo   clientInfo `json:"clientInfo"`
	Capabilities any        `json:"capabilities"`
}

// experimentalApi gates thread/settings/update, collaborationMode/list and experimental notifications.
type clientCapabilities struct {
	ExperimentalAPI    bool `json:"experimentalApi"`
	RequestAttestation bool `json:"requestAttestation"`
}

type threadStartParams struct {
	Cwd            string         `json:"cwd,omitempty"`
	Model          string         `json:"model,omitempty"`
	ApprovalPolicy any            `json:"approvalPolicy,omitempty"`
	Config         map[string]any `json:"config,omitempty"`
}

type threadStartResponse struct {
	ServiceTier     string     `json:"serviceTier"`
	Thread          threadInfo `json:"thread"`
	Model           string     `json:"model"`
	ReasoningEffort *string    `json:"reasoningEffort"`
}

type threadInfo struct {
	Name            string    `json:"name,omitempty"`
	ID              string    `json:"id"`
	Cwd             string    `json:"cwd"`
	Model           string    `json:"model,omitempty"`
	ModelProvider   string    `json:"modelProvider,omitempty"`
	ReasoningEffort *string   `json:"reasoningEffort,omitempty"`
	Path            *string   `json:"path,omitempty"`
	HistoryMode     string    `json:"historyMode,omitempty"`
	Turns           []rawTurn `json:"turns,omitempty"`
}

type rawTurn struct {
	ID    string            `json:"id"`
	Items []json.RawMessage `json:"items"`
}

type threadResumeParams struct {
	ThreadID      string         `json:"threadId"`
	ExcludeTurns  bool           `json:"excludeTurns,omitempty"`
	Cwd           string         `json:"cwd,omitempty"`
	Model         string         `json:"model,omitempty"`
	ModelProvider string         `json:"modelProvider,omitempty"`
	Config        map[string]any `json:"config,omitempty"`
}

type threadResumeResponse struct {
	ServiceTier       string                  `json:"serviceTier"`
	Thread            threadInfo              `json:"thread"`
	Model             string                  `json:"model"`
	ReasoningEffort   *string                 `json:"reasoningEffort"`
	CollaborationMode *codexCollaborationMode `json:"collaborationMode"`
	ApprovalPolicy    json.RawMessage         `json:"approvalPolicy"`
	Sandbox           struct {
		Type string `json:"type"`
	} `json:"sandbox"`
}

type threadForkParams struct {
	LastTurnID    string         `json:"lastTurnId,omitempty"`
	ThreadID      string         `json:"threadId"`
	ExcludeTurns  bool           `json:"excludeTurns,omitempty"`
	Cwd           string         `json:"cwd,omitempty"`
	ModelProvider string         `json:"modelProvider,omitempty"`
	Config        map[string]any `json:"config,omitempty"`
}

type threadForkResponse struct {
	ServiceTier     string     `json:"serviceTier"`
	Thread          threadInfo `json:"thread"`
	Model           string     `json:"model"`
	ReasoningEffort *string    `json:"reasoningEffort"`
}

type threadReadParams struct {
	ThreadID     string `json:"threadId"`
	IncludeTurns bool   `json:"includeTurns,omitempty"`
}

type threadReadResponse struct {
	Thread threadInfo `json:"thread"`
}

type threadTurnsListParams struct {
	ThreadID      string  `json:"threadId"`
	Cursor        *string `json:"cursor,omitempty"`
	Limit         int     `json:"limit"`
	SortDirection string  `json:"sortDirection"`
	ItemsView     string  `json:"itemsView"`
}

type threadTurnsListResponse struct {
	Data       []rawTurn `json:"data"`
	NextCursor *string   `json:"nextCursor"`
}

type threadUnsubscribeParams struct {
	ThreadID string `json:"threadId"`
}

type threadSetNameParams struct {
	ThreadID string `json:"threadId"`
	Name     string `json:"name"`
}

type threadSettingsUpdateParams struct {
	ThreadID          string                  `json:"threadId"`
	CollaborationMode *codexCollaborationMode `json:"collaborationMode,omitempty"`
	ApprovalPolicy    any                     `json:"approvalPolicy,omitempty"`
	SandboxPolicy     any                     `json:"sandboxPolicy,omitempty"`
}

type codexCollaborationMode struct {
	Mode     string                    `json:"mode"`
	Settings collaborationModeSettings `json:"settings"`
}

type collaborationModeSettings struct {
	Model                 string  `json:"model"`
	ReasoningEffort       *string `json:"reasoning_effort"`
	DeveloperInstructions *string `json:"developer_instructions"`
}

type configReadParams struct {
	Cwd           string `json:"cwd,omitempty"`
	IncludeLayers bool   `json:"includeLayers"`
}

type configReadResponse struct {
	Config map[string]any `json:"config"`
}

type threadListParams struct {
	Cursor         *string  `json:"cursor,omitempty"`
	Limit          *int     `json:"limit,omitempty"`
	Cwd            any      `json:"cwd,omitempty"`
	SourceKinds    []string `json:"sourceKinds,omitempty"`
	ModelProviders []string `json:"modelProviders,omitempty"`
	UseStateDBOnly bool     `json:"useStateDbOnly,omitempty"`
}

type threadListResponse struct {
	Data       []threadSummary `json:"data"`
	NextCursor *string         `json:"nextCursor,omitempty"`
}

type modelListParams struct {
	Cursor        *string `json:"cursor,omitempty"`
	Limit         *int    `json:"limit,omitempty"`
	IncludeHidden *bool   `json:"includeHidden,omitempty"`
}

type modelListResponse struct {
	Data       []codexModel `json:"data"`
	NextCursor *string      `json:"nextCursor,omitempty"`
}

type modelServiceTier struct {
	ID          string `json:"id"`
	Description string `json:"description"`
}

type codexModel struct {
	ServiceTiers              []modelServiceTier      `json:"serviceTiers"`
	AdditionalSpeedTiers      []string                `json:"additionalSpeedTiers"`
	ID                        string                  `json:"id"`
	DisplayName               string                  `json:"displayName"`
	Description               string                  `json:"description"`
	Hidden                    bool                    `json:"hidden"`
	SupportedReasoningEfforts []reasoningEffortOption `json:"supportedReasoningEfforts"`
	DefaultReasoningEffort    string                  `json:"defaultReasoningEffort"`
	IsDefault                 bool                    `json:"isDefault"`
}

type reasoningEffortOption struct {
	ReasoningEffort string `json:"reasoningEffort"`
	Description     string `json:"description"`
}

type threadSummary struct {
	ID        string  `json:"id"`
	Cwd       string  `json:"cwd"`
	Name      *string `json:"name"`
	Preview   string  `json:"preview"`
	UpdatedAt int64   `json:"updatedAt"`
}

type turnStartParams struct {
	ServiceTier         acp.Patch[string] `json:"serviceTier,omitzero"`
	ClientUserMessageID string            `json:"clientUserMessageId,omitempty"`
	ThreadID            string            `json:"threadId"`
	Input               []any             `json:"input"`
	ApprovalPolicy      any               `json:"approvalPolicy,omitempty"`
	SandboxPolicy       any               `json:"sandboxPolicy,omitempty"`
	Model               string            `json:"model,omitempty"`
	Effort              string            `json:"effort,omitempty"`
}

type turnStartResponse struct {
	Turn turn `json:"turn"`
}

type turn struct {
	ID     string     `json:"id"`
	Status string     `json:"status"`
	Error  *turnError `json:"error,omitempty"`
}

type turnError struct {
	Message           string          `json:"message"`
	CodexErrorInfo    json.RawMessage `json:"codexErrorInfo,omitempty"`
	AdditionalDetails string          `json:"additionalDetails,omitempty"`
}

func (e *turnError) Error() string {
	message := readableServiceErrorMessage(e.Message)
	if message == "" {
		message = "codex turn failed"
	}
	if e.AdditionalDetails != "" {
		message += ": " + e.AdditionalDetails
	}
	return message
}

type turnCompleted struct {
	ThreadID string `json:"threadId"`
	Turn     turn   `json:"turn"`
}

type turnInterruptParams struct {
	ThreadID string `json:"threadId"`
	TurnID   string `json:"turnId"`
}

type turnSteerParams struct {
	ThreadID            string `json:"threadId"`
	ExpectedTurnID      string `json:"expectedTurnId"`
	ClientUserMessageID string `json:"clientUserMessageId,omitempty"`
	Input               []any  `json:"input"`
}

type turnSteerResponse struct {
	TurnID string `json:"turnId"`
}

type threadArchiveParams struct {
	ThreadID string `json:"threadId"`
}

type execApprovalParams struct {
	Kind                            string                   `json:"kind,omitempty"`
	ThreadID                        string                   `json:"threadId"`
	TurnID                          string                   `json:"turnId"`
	ItemID                          string                   `json:"itemId"`
	ApprovalID                      string                   `json:"approvalId,omitempty"`
	Reason                          string                   `json:"reason,omitempty"`
	Command                         string                   `json:"command,omitempty"`
	Cwd                             string                   `json:"cwd,omitempty"`
	ProposedExecpolicyAmendment     []string                 `json:"proposedExecpolicyAmendment,omitempty"`
	ProposedNetworkPolicyAmendments []networkPolicyAmendment `json:"proposedNetworkPolicyAmendments,omitempty"`
	NetworkApprovalContext          *networkApprovalContext  `json:"networkApprovalContext,omitempty"`
	AvailableDecisions              []json.RawMessage        `json:"availableDecisions,omitempty"`
}

type execApprovalResponse struct {
	Decision any `json:"decision"`
}

type networkApprovalContext struct {
	Host     string `json:"host"`
	Protocol string `json:"protocol,omitempty"`
}

type networkPolicyAmendment struct {
	Host   string `json:"host"`
	Action string `json:"action"`
}

type fileApprovalParams struct {
	ThreadID  string `json:"threadId"`
	TurnID    string `json:"turnId"`
	ItemID    string `json:"itemId"`
	Reason    string `json:"reason,omitempty"`
	GrantRoot string `json:"grantRoot,omitempty"`
}

type fileApprovalResponse struct {
	Decision string `json:"decision"`
}

type permissionsApprovalParams struct {
	ThreadID      string         `json:"threadId"`
	TurnID        string         `json:"turnId"`
	ItemID        string         `json:"itemId"`
	EnvironmentID *string        `json:"environmentId,omitempty"`
	StartedAtMs   int64          `json:"startedAtMs"`
	Cwd           string         `json:"cwd"`
	Reason        string         `json:"reason,omitempty"`
	Permissions   map[string]any `json:"permissions"`
}

type permissionsApprovalResponse struct {
	Permissions      map[string]any `json:"permissions"`
	Scope            string         `json:"scope"`
	StrictAutoReview bool           `json:"strictAutoReview"`
}

type elicitationParams struct {
	ThreadID        string          `json:"threadId"`
	TurnID          string          `json:"turnId"`
	ServerName      string          `json:"serverName"`
	Mode            string          `json:"mode"`
	Message         string          `json:"message"`
	RequestedSchema json.RawMessage `json:"requestedSchema"`
	URL             string          `json:"url"`
	ElicitationID   string          `json:"elicitationId"`
	Meta            map[string]any  `json:"_meta"`
}

type userInputParams struct {
	ThreadID         string              `json:"threadId"`
	TurnID           string              `json:"turnId"`
	ItemID           string              `json:"itemId"`
	Questions        []userInputQuestion `json:"questions"`
	AutoResolutionMs *int64              `json:"autoResolutionMs"`
}

type userInputQuestion struct {
	ID       string            `json:"id"`
	Header   string            `json:"header"`
	Question string            `json:"question"`
	IsOther  bool              `json:"isOther"`
	IsSecret bool              `json:"isSecret"`
	Options  []userInputOption `json:"options"`
}

type userInputOption struct {
	Label       string `json:"label"`
	Description string `json:"description"`
}

type userInputResponse struct {
	Answers map[string]userInputAnswer `json:"answers"`
}

type userInputAnswer struct {
	Answers []string `json:"answers"`
}

func emptyUserInputResponse() userInputResponse {
	return userInputResponse{Answers: map[string]userInputAnswer{}}
}

type elicitationResponse struct {
	Action  string `json:"action"`
	Content any    `json:"content"`
	Meta    any    `json:"_meta"`
}

func (c *codexClient) initialize(ctx context.Context, p initializeParams) error {
	if err := c.rpc.call(ctx, "initialize", p, nil); err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(ctx, rpcRequestTimeout)
	defer cancel()
	return c.rpc.send(ctx, rpcMessage{Method: "initialized", Params: json.RawMessage(`{}`)})
}

func (c *codexClient) threadStart(ctx context.Context, p threadStartParams) (threadStartResponse, error) {
	var out threadStartResponse
	err := c.rpc.call(ctx, "thread/start", p, &out)
	return out, explainConfigLoadError(err, c.workDir)
}

func (c *codexClient) turnStart(ctx context.Context, p turnStartParams) (turnStartResponse, error) {
	var out turnStartResponse
	err := c.rpc.call(ctx, "turn/start", p, &out)
	return out, err
}

func (c *codexClient) turnInterrupt(ctx context.Context, p turnInterruptParams) error {
	return c.rpc.call(ctx, "turn/interrupt", p, nil)
}

func (c *codexClient) turnSteer(ctx context.Context, p turnSteerParams) error {
	var out turnSteerResponse
	if err := c.rpc.call(ctx, "turn/steer", p, &out); err != nil {
		return err
	}
	if out.TurnID != p.ExpectedTurnID {
		// Delivery is ambiguous, so the host must not resend the input.
		return fmt.Errorf("turn/steer acknowledged turn %q, expected %q", out.TurnID, p.ExpectedTurnID)
	}
	return nil
}

func (c *codexClient) threadResume(ctx context.Context, p threadResumeParams) (threadResumeResponse, error) {
	var out threadResumeResponse
	err := c.rpc.call(ctx, "thread/resume", p, &out)
	return out, explainConfigLoadError(err, c.workDir)
}

func (c *codexClient) threadFork(ctx context.Context, p threadForkParams) (threadForkResponse, error) {
	var out threadForkResponse
	err := c.rpc.call(ctx, "thread/fork", p, &out)
	return out, explainConfigLoadError(err, c.workDir)
}

func (c *codexClient) threadRead(ctx context.Context, p threadReadParams) (threadReadResponse, error) {
	var out threadReadResponse
	err := c.rpc.call(ctx, "thread/read", p, &out)
	return out, err
}

// Codex writes a thread's rollout on its first user message, so a created but
// never prompted thread cannot be resumed. It is still live and readable.
func (c *codexClient) threadResumeOrRead(ctx context.Context, p threadResumeParams) (resp threadResumeResponse, materialized bool, err error) {
	resp, err = c.threadResume(ctx, p)
	if err != nil && activeWriterErrorPattern.MatchString(err.Error()) {
		return resp, true, &acp.RequestError{
			Code:    -32600,
			Message: "This Codex session is in use by another Codex client (the Codex app, the CLI or an IDE extension). Close the session there or quit that client, then try again.",
			Data:    acpjson.Raw(map[string]any{"reason": "thread_active_writer", "threadId": p.ThreadID, "details": err.Error()}),
		}
	}
	if err == nil || !isMissingRolloutError(err) {
		return resp, true, err
	}
	read, readErr := c.threadRead(ctx, threadReadParams{ThreadID: p.ThreadID})
	if readErr != nil {
		return resp, true, err
	}
	return threadResumeResponse{Thread: read.Thread, Model: read.Thread.Model, ReasoningEffort: read.Thread.ReasoningEffort}, false, nil
}

var activeWriterErrorPattern = regexp.MustCompile(`\bthread \S+ already has an active writer\b`)

func isMissingRolloutError(err error) bool {
	return err != nil && strings.Contains(err.Error(), "no rollout found for thread id")
}

// isMissingThreadError reports that Codex keeps no thread under an ID. Unlike
// isUnknownThreadError it leaves out other "not found" failures, such as a
// model a resume names, which do not mean the session is gone.
func isMissingThreadError(err error) bool {
	if err == nil {
		return false
	}
	msg := err.Error()
	return strings.Contains(msg, "no rollout found") || strings.Contains(msg, "invalid thread id:") || strings.Contains(msg, "invalid session id:")
}

// isUnknownThreadError reports that Codex has no persisted thread under an ID,
// including IDs it cannot parse: ACP session IDs are opaque strings.
func isUnknownThreadError(err error) bool {
	if err == nil {
		return false
	}
	msg := err.Error()
	return isMissingThreadError(err) || strings.Contains(msg, "thread not loaded:") || strings.Contains(strings.ToLower(msg), "not found")
}

func (c *codexClient) threadReadWithHistory(ctx context.Context, threadID string) (threadReadResponse, error) {
	read, err := c.threadRead(ctx, threadReadParams{ThreadID: threadID})
	if err != nil {
		return read, err
	}
	// Legacy stores re-read their rollout for each page. Older app-servers do
	// not report historyMode or implement pagination, so keep their full read.
	if read.Thread.HistoryMode != "paginated" {
		return c.threadRead(ctx, threadReadParams{ThreadID: threadID, IncludeTurns: true})
	}
	read.Thread.Turns = nil
	var cursor *string
	seen := make(map[string]bool)
	for {
		var page threadTurnsListResponse
		if err := c.rpc.call(ctx, "thread/turns/list", threadTurnsListParams{
			ThreadID: threadID, Cursor: cursor, Limit: 50, SortDirection: "desc", ItemsView: "full",
		}, &page); err != nil {
			return threadReadResponse{}, fmt.Errorf("thread/turns/list: %w", err)
		}
		read.Thread.Turns = append(read.Thread.Turns, page.Data...)
		cursor = page.NextCursor
		if cursor == nil || *cursor == "" {
			break
		}
		if seen[*cursor] {
			return threadReadResponse{}, fmt.Errorf("Codex returned a repeated thread history cursor")
		}
		seen[*cursor] = true
	}
	// Pages contain newest turns first, but each turn's items are chronological.
	slices.Reverse(read.Thread.Turns)
	return read, nil
}

func (c *codexClient) threadUnsubscribe(ctx context.Context, p threadUnsubscribeParams) error {
	// With thread_unload_delay_secs=0, unsubscribe acknowledges detachment
	// before the writer is released. An immediate rename or resume can see
	// a transient "thread not found" until thread/closed arrives.
	c.mu.Lock()
	done := c.unloading[p.ThreadID]
	if done == nil {
		done = make(chan struct{})
		c.unloading[p.ThreadID] = done
	}
	c.mu.Unlock()
	defer func() {
		c.mu.Lock()
		if c.unloading[p.ThreadID] == done {
			delete(c.unloading, p.ThreadID)
		}
		c.mu.Unlock()
	}()
	var reply struct {
		Status string `json:"status"`
	}
	if err := c.rpc.call(ctx, "thread/unsubscribe", p, &reply); err != nil || reply.Status != "unsubscribed" {
		return err
	}
	select {
	case <-done:
	case <-ctx.Done():
		return ctx.Err()
	case <-c.rpc.done:
	case <-time.After(2 * time.Second):
		// Older servers and threads with other subscribers can stay loaded.
	}
	return nil
}

func (c *codexClient) threadSetName(ctx context.Context, p threadSetNameParams) error {
	return c.rpc.call(ctx, "thread/name/set", p, nil)
}

func (c *codexClient) threadSettingsUpdate(ctx context.Context, p threadSettingsUpdateParams) error {
	return c.rpc.call(ctx, "thread/settings/update", p, nil)
}

func (c *codexClient) configRead(ctx context.Context, p configReadParams) (configReadResponse, error) {
	var out configReadResponse
	err := c.rpc.call(ctx, "config/read", p, &out)
	return out, err
}

func (c *codexClient) threadArchive(ctx context.Context, p threadArchiveParams) error {
	return c.rpc.call(ctx, "thread/archive", p, nil)
}

func (c *codexClient) threadList(ctx context.Context, p threadListParams) (threadListResponse, error) {
	var out threadListResponse
	err := c.rpc.call(ctx, "thread/list", p, &out)
	return out, err
}

func (c *codexClient) modelList(ctx context.Context, p modelListParams) (modelListResponse, error) {
	var out modelListResponse
	err := c.rpc.call(ctx, "model/list", p, &out)
	return out, err
}
