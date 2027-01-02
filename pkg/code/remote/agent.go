// Package remote runs an agent of another computer: its host keeps the session
// and does the work, and this side shows and controls it over AHP.
package remote

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/adrianliechti/wingman-agent/pkg/code"
	"github.com/adrianliechti/wingman-agent/pkg/fileuri"
	"github.com/google/uuid"
	"github.com/microsoft/agent-host-protocol/clients/go/ahp"
	types "github.com/microsoft/agent-host-protocol/clients/go/ahptypes"
	"github.com/microsoft/agent-host-protocol/clients/go/ahpws"
)

const (
	requestTimeout = 30 * time.Second
	pingInterval   = 20 * time.Second
	pingTimeout    = 15 * time.Second
	maxRetryDelay  = 15 * time.Second
	closeTimeout   = 3 * time.Second
	resendTime     = 100 * time.Millisecond
	// Events beyond the buffer are dropped, and a snapshot carries a whole chat with its images.
	eventBuffer = 1 << 16
	readLimit   = 256 << 20

	canonicalPrefix = "ahp-session:/wingman/"
)

var errDisconnected = errors.New("not connected")

type Config struct {
	Computer string // the name people know it by
	URL      string // of the computer's host
	// Transport reaches the host.
	Transport http.RoundTripper
	Provider  string // the agent's ID there
	// Folder is where to work, as that computer names it. Without one, only
	// sessions that exist can be opened, whatever folder they are in.
	Folder string
	TUI    bool // ask the host for the terminal's skills
}

// Agent implements code.Agent for an agent of another computer.
type Agent struct {
	config    Config
	workspace code.Workspace // empty: the files are not here

	ctx  context.Context
	stop context.CancelFunc
	work sync.WaitGroup

	mu       sync.Mutex
	folder   string
	client   *ahp.Client // nil while disconnected
	clientID string
	online   chan struct{} // closed once connected again
	links    int           // connections made so far
	root     types.RootState
	sessions map[string]*session
	known    map[string]string // resources of listed sessions by ID
	ui       code.UI
	onUpdate func(string)
	detached bool

	ackMu sync.Mutex
	acks  map[ack]chan error
}

type ack struct {
	client string
	seq    int64
}

var (
	_ code.Agent                   = (*Agent)(nil)
	_ code.UnattendedAgent         = (*Agent)(nil)
	_ code.TurnSteerer             = (*Agent)(nil)
	_ code.TurnFeatureProvider     = (*Agent)(nil)
	_ code.CommandProvider         = (*Agent)(nil)
	_ code.SessionUpdateSource     = (*Agent)(nil)
	_ code.HistorySnapshotProvider = (*Agent)(nil)
	_ code.HistoryVersionProvider  = (*Agent)(nil)
)

// New connects to the computer. Close ends the connection, not the sessions there.
func New(ctx context.Context, config Config) (*Agent, error) {
	if len(config.Folder) > 1 && (config.Folder[1] == ':' || strings.HasPrefix(config.Folder, `\\`)) {
		config.Folder = strings.ReplaceAll(config.Folder, `\`, "/") // Windows, whose URIs have slashes
	}
	a := &Agent{
		config:   config,
		folder:   config.Folder,
		online:   make(chan struct{}),
		sessions: map[string]*session{},
		known:    map[string]string{},
		acks:     map[ack]chan error{},
	}
	a.ctx, a.stop = context.WithCancel(context.WithoutCancel(ctx))
	client, err := a.connect(ctx)
	if err != nil {
		a.stop()
		return nil, err
	}
	a.work.Go(func() { a.keepConnected(client) })
	a.mu.Lock()
	known := slices.ContainsFunc(a.root.Agents, func(info types.AgentInfo) bool { return info.Provider == config.Provider })
	a.mu.Unlock()
	if !known {
		_ = a.Close()
		return nil, fmt.Errorf("%s has no agent %q", config.Computer, config.Provider)
	}
	return a, nil
}

func (a *Agent) Name() string               { return a.config.Provider + "@" + a.config.Computer }
func (a *Agent) Workspace() *code.Workspace { return &a.workspace }

// The host resolves skills for both completions and messages. Other clients
// in the same chat can have a different set of skills.
func (a *Agent) promptMeta() map[string]json.RawMessage {
	if a.config.TUI {
		return map[string]json.RawMessage{"wingman.tui": json.RawMessage("true")}
	}
	return nil
}

// Location is where the agent works.
func (a *Agent) Location() (computer, folder string) {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.config.Computer, a.folder
}

func (a *Agent) SetUI(ui code.UI) {
	a.mu.Lock()
	a.ui = ui
	a.mu.Unlock()
}

func (a *Agent) SetSessionUpdateHandler(fn func(string)) {
	a.mu.Lock()
	a.onUpdate = fn
	a.mu.Unlock()
}

// Detach leaves what runs on the other computer running from now on.
func (a *Agent) Detach() {
	a.mu.Lock()
	a.detached = true
	a.mu.Unlock()
}

func (a *Agent) Close() error {
	ctx, cancel := context.WithTimeout(context.Background(), closeTimeout)
	defer cancel()
	a.mu.Lock()
	sessions := make([]*session, 0, len(a.sessions))
	for _, s := range a.sessions {
		sessions = append(sessions, s)
	}
	a.mu.Unlock()
	for _, s := range sessions {
		a.discardUnused(ctx, s)
	}
	a.stop()
	a.mu.Lock()
	client := a.client
	a.client = nil
	a.mu.Unlock()
	if client != nil {
		_ = client.Shutdown(ctx)
	}
	a.work.Wait()
	return nil
}

func (a *Agent) connect(ctx context.Context) (*ahp.Client, error) {
	ctx, cancel := context.WithTimeout(ctx, requestTimeout)
	defer cancel()
	transport, err := ahpws.Connect(ctx, a.config.URL+"/ahp", ahpws.DialOptions{HTTPClient: &http.Client{Transport: a.config.Transport}, ReadLimit: readLimit})
	if err != nil {
		return nil, fmt.Errorf("connect to %s: %w", a.config.Computer, err)
	}
	client, err := ahp.Connect(ctx, transport, ahp.Config{DefaultRequestTimeout: requestTimeout, SubscriptionBuffer: eventBuffer})
	if err != nil {
		return nil, err
	}
	id := "wingman-" + uuid.NewString()
	if err := a.attach(ctx, client, id); err != nil {
		_ = client.Shutdown(ctx)
		return nil, fmt.Errorf("connect to %s: %w", a.config.Computer, err)
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.ctx.Err() != nil {
		go func() { _ = client.Shutdown(context.Background()) }()
		return nil, a.ctx.Err()
	}
	a.client, a.clientID = client, id
	a.links++
	close(a.online)
	for _, s := range a.sessions {
		s.publish()
	}
	return client, nil
}

// attach follows the host and, after a lost connection, the open sessions.
func (a *Agent) attach(ctx context.Context, client *ahp.Client, id string) error {
	if _, err := client.Initialize(ctx, id, types.SupportedProtocolVersions(), nil); err != nil {
		return err
	}
	err := a.follow(ctx, client, id, types.RootResourceURI, func(state types.SnapshotState) error {
		if state.Root == nil {
			return errors.New("the host did not describe itself")
		}
		a.root = *state.Root
		return nil
	}, func(action types.StateAction) *session {
		ahp.ApplyActionToRoot(&a.root, action)
		return nil
	})
	if err != nil {
		return err
	}
	a.mu.Lock()
	sessions := make([]*session, 0, len(a.sessions))
	for _, s := range a.sessions {
		sessions = append(sessions, s)
	}
	a.mu.Unlock()
	for _, s := range sessions {
		err := a.open(ctx, client, id, s)
		var rpc *ahp.RPCError
		if errors.As(err, &rpc) {
			a.mu.Lock()
			s.gone = err
			s.publish()
			a.mu.Unlock()
			continue
		}
		if err != nil {
			return err
		}
		a.mu.Lock()
		s.gone = nil
		a.mu.Unlock()
	}
	return nil
}

// safely keeps a faulty host from ending this process: the SDK panics on a
// turn whose start is no valid time.
func safely(apply func(types.StateAction) *session, action types.StateAction) (s *session, err error) {
	defer func() {
		if reason := recover(); reason != nil {
			err = fmt.Errorf("invalid change: %v", reason)
		}
	}()
	return apply(action), nil
}

// follow subscribes to a channel. install and apply run with a.mu held; apply
// names the session whose state it changed.
func (a *Agent) follow(ctx context.Context, client *ahp.Client, id, channel string, install func(types.SnapshotState) error, apply func(types.StateAction) *session) error {
	result, sub, err := client.Subscribe(ctx, channel)
	if err != nil {
		return err
	}
	if result.Snapshot == nil {
		sub.Close()
		return errors.New("the host sent no state")
	}
	a.mu.Lock()
	err = install(result.Snapshot.State)
	a.mu.Unlock()
	if err != nil {
		sub.Close()
		return err
	}
	from := result.Snapshot.FromSeq
	a.work.Go(func() {
		for event := range sub.Events() {
			switch event := event.(type) {
			case ahp.SubscriptionEventAction:
				envelope := event.Envelope
				if envelope.ServerSeq > from && envelope.RejectionReason == nil {
					a.mu.Lock()
					// What a lost connection still delivers must not change the state of the next one.
					select {
					case <-client.Done():
						a.mu.Unlock()
						return
					default:
					}
					s, err := safely(apply, envelope.Action)
					a.mu.Unlock()
					if err != nil {
						slog.Warn("remote agent: start again from the host's state", "computer", a.config.Computer, "error", err)
						a.work.Go(func() { _ = client.Shutdown(a.ctx) })
						return
					}
					if s != nil {
						a.changed(s)
					} else if _, ok := envelope.Action.Value.(*types.RootAgentsChangedAction); ok {
						a.catalogueChanged()
					}
				}
				if origin := envelope.Origin; origin != nil && origin.ClientId == id {
					a.acknowledge(ack{id, origin.ClientSeq}, envelope.RejectionReason)
				}
			case ahp.SubscriptionEventSessionRemoved:
				a.removed(event.Params.Session)
			}
		}
	})
	return nil
}

func (a *Agent) removed(resource string) {
	a.mu.Lock()
	defer a.mu.Unlock()
	for id, s := range a.sessions {
		if s.resource == resource {
			s.gone = code.ErrSessionNotFound
			s.publish()
			delete(a.sessions, id)
		}
	}
}

// keepConnected notices a lost connection and makes a new one until Close.
func (a *Agent) keepConnected(client *ahp.Client) {
	for {
		a.watch(client)
		a.mu.Lock()
		a.client, a.online = nil, make(chan struct{})
		a.mu.Unlock()
		_ = client.Shutdown(a.ctx)
		client = a.reconnect()
		if client == nil {
			return
		}
	}
}

func (a *Agent) watch(client *ahp.Client) {
	ticker := time.NewTicker(pingInterval)
	defer ticker.Stop()
	for {
		select {
		case <-a.ctx.Done():
			return
		case <-client.Done():
			return
		case <-ticker.C:
			ctx, cancel := context.WithTimeout(a.ctx, pingTimeout)
			err := client.Ping(ctx)
			cancel()
			if err != nil {
				return
			}
		}
	}
}

func (a *Agent) reconnect() *ahp.Client {
	told := false
	for delay := time.Second; a.ctx.Err() == nil; delay = min(2*delay, maxRetryDelay) {
		client, err := a.connect(a.ctx)
		if err == nil {
			if told {
				a.notify("", code.Notice{Message: "Connected to " + a.config.Computer + " again."})
			}
			a.mu.Lock()
			sessions := make([]*session, 0, len(a.sessions))
			for _, s := range a.sessions {
				sessions = append(sessions, s)
			}
			a.mu.Unlock()
			for _, s := range sessions {
				a.changed(s)
			}
			return client
		}
		if !told && a.ctx.Err() == nil {
			told = true
			a.notify("", code.Notice{Severity: "warning", Message: "The connection to " + a.config.Computer + " is lost. Its work goes on there; reconnecting…"})
		}
		select {
		case <-a.ctx.Done():
		case <-time.After(delay):
		}
	}
	return nil
}

// notify shows a notice in one session, or in every open one.
func (a *Agent) notify(sessionID string, notice code.Notice) {
	a.mu.Lock()
	ui, ok := a.ui.(interface{ Notice(string, code.Notice) })
	ids := []string{sessionID}
	if sessionID == "" {
		ids = ids[:0]
		for id := range a.sessions {
			ids = append(ids, id)
		}
	}
	a.mu.Unlock()
	if !ok {
		return
	}
	for _, id := range ids {
		ui.Notice(id, notice)
	}
}

func (a *Agent) request(ctx context.Context, method string, params, out any) error {
	a.mu.Lock()
	client := a.client
	a.mu.Unlock()
	if client == nil {
		return a.unreachable()
	}
	err := client.Request(ctx, method, params, out)
	if errors.Is(err, ahp.ErrShutdown) {
		return a.unreachable()
	}
	var rpc *ahp.RPCError
	if errors.As(err, &rpc) {
		if rpc.Code == types.ErrorCodeSessionNotFound {
			return code.ErrSessionNotFound
		}
		return errors.New(rpc.Message)
	}
	return err
}

func (a *Agent) unreachable() error {
	return fmt.Errorf("%s: %w", a.config.Computer, errDisconnected)
}

// dispatch sends an action and waits for the host's answer.
func (a *Agent) dispatch(ctx context.Context, channel string, action types.StateAction) error {
	a.mu.Lock()
	client, id := a.client, a.clientID
	a.mu.Unlock()
	if client == nil {
		return a.unreachable()
	}
	ctx, cancel := context.WithTimeout(ctx, requestTimeout)
	defer cancel()
	// The answer can arrive before Dispatch names the action's number.
	a.ackMu.Lock()
	handle, err := client.Dispatch(ctx, channel, action)
	key, answer := ack{id, handle.ClientSeq}, make(chan error, 1)
	if err == nil {
		a.acks[key] = answer
	}
	a.ackMu.Unlock()
	if err != nil {
		if errors.Is(err, ahp.ErrShutdown) {
			return a.unreachable()
		}
		return err
	}
	defer func() {
		a.ackMu.Lock()
		delete(a.acks, key)
		a.ackMu.Unlock()
	}()
	select {
	case err := <-answer:
		return err
	case <-client.Done():
		return a.unreachable()
	case <-ctx.Done():
		return ctx.Err()
	}
}

func (a *Agent) acknowledge(key ack, rejection *string) {
	a.ackMu.Lock()
	answer := a.acks[key]
	delete(a.acks, key)
	a.ackMu.Unlock()
	if answer == nil {
		return
	}
	var err error
	if rejection != nil {
		err = errors.New(*rejection)
	}
	answer <- err
}

func (a *Agent) ListSessions(ctx context.Context) ([]code.SessionInfo, error) {
	listed, err := a.listSessions(ctx)
	if err != nil {
		return nil, err
	}
	folder := a.directory()
	if folder == nil {
		return listed, nil
	}
	return slices.DeleteFunc(listed, func(info code.SessionInfo) bool { return fileuri.FromPath(info.Dir) != *folder }), nil
}

// directory is the URI of the folder to work in, if there is one.
func (a *Agent) directory() *string {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.folder == "" {
		return nil
	}
	return new(fileuri.FromPath(a.folder))
}

// listSessions lists the agent's sessions in every folder of the computer.
func (a *Agent) listSessions(ctx context.Context) ([]code.SessionInfo, error) {
	// The host lists an agent's sessions once the agent runs.
	err := a.request(ctx, "resolveSessionConfig", types.ResolveSessionConfigParams{
		Channel: types.RootResourceURI, Provider: &a.config.Provider, WorkingDirectory: a.directory(),
		Meta: map[string]json.RawMessage{"wingman.listing": json.RawMessage("true")},
	}, nil)
	if err != nil {
		return nil, err
	}
	var list types.ListSessionsResult
	if err := a.request(ctx, "listSessions", types.ListSessionsParams{Channel: types.RootResourceURI}, &list); err != nil {
		return nil, err
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	var result []code.SessionInfo
	for _, item := range list.Items {
		if item.Provider != a.config.Provider {
			continue
		}
		info := code.SessionInfo{ID: sessionID(item.Resource), Title: item.Title, Dir: firstPath(item.WorkingDirectories)}
		info.UpdatedAt, _ = time.Parse(time.RFC3339Nano, item.ModifiedAt)
		if strings.ContainsFunc(info.ID, unusual) {
			continue
		}
		a.known[info.ID] = item.Resource
		if s := a.sessions[info.ID]; s != nil && s.unused {
			continue
		}
		result = append(result, info)
	}
	return result, nil
}

func firstPath(uris []string) string {
	if len(uris) == 0 {
		return ""
	}
	path, _ := fileuri.Path(uris[0])
	return path
}

// sessionID shortens a session's address to what its agent, or its creator, calls it.
func sessionID(resource string) string {
	if rest, ok := strings.CutPrefix(resource, canonicalPrefix); ok {
		if parts := strings.Split(rest, "/"); len(parts) > 1 {
			if id, err := base64.RawURLEncoding.DecodeString(parts[1]); err == nil && len(id) > 0 {
				return string(id)
			}
		}
	}
	return strings.TrimPrefix(resource, "ahp-session:/")
}

// unusual characters would run commands where the user pastes the ID.
func unusual(r rune) bool {
	return !(r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || strings.ContainsRune("-._:/@+=", r))
}

func (a *Agent) NewSession(ctx context.Context) (string, error) {
	folder := a.directory()
	if folder == nil {
		return "", errors.New("a folder is required")
	}
	id := uuid.NewString()
	s := newSession(id, "ahp-session:/"+id)
	s.unused = true
	err := a.request(ctx, "createSession", types.CreateSessionParams{
		Channel: s.resource, Provider: &a.config.Provider, WorkingDirectories: []string{*folder},
	}, nil)
	if err != nil {
		return "", err
	}
	if err := a.add(ctx, s); err != nil {
		return "", err
	}
	return id, nil
}

func (a *Agent) LoadSession(ctx context.Context, id string) error {
	a.mu.Lock()
	open := a.sessions[id]
	resource := a.known[id]
	var gone error
	if open != nil {
		resource, gone = open.resource, open.gone
	}
	a.mu.Unlock()
	if open != nil && gone == nil {
		a.discardOthers(id)
		return nil
	}
	if resource == "" {
		if _, err := a.listSessions(ctx); err != nil {
			return err
		}
		a.mu.Lock()
		resource = a.known[id]
		a.mu.Unlock()
		if resource == "" {
			return fmt.Errorf("%s on %s: %w", id, a.config.Computer, code.ErrSessionNotFound)
		}
	}
	return a.add(ctx, newSession(id, resource))
}

// add opens a session and drops the ones nothing was said in.
func (a *Agent) add(ctx context.Context, s *session) error {
	a.mu.Lock()
	client, clientID := a.client, a.clientID
	a.mu.Unlock()
	if client == nil {
		return a.unreachable()
	}
	if err := a.open(ctx, client, clientID, s); err != nil {
		return err
	}
	a.mu.Lock()
	if a.client != client {
		a.mu.Unlock()
		return a.unreachable()
	}
	if dir := firstPath(s.state.WorkingDirectories); a.folder == "" {
		a.folder = dir
	}
	a.sessions[s.id] = s
	a.mu.Unlock()
	a.changed(s)
	a.refreshCommands(s)
	a.discardOthers(s.id)
	return nil
}

func (a *Agent) open(ctx context.Context, client *ahp.Client, clientID string, s *session) error {
	var chat string
	err := a.follow(ctx, client, clientID, s.resource, func(state types.SnapshotState) error {
		if state.Session == nil {
			return errors.New("the host sent no session")
		}
		if failure := state.Session.CreationError; failure != nil {
			return errors.New(failure.Message)
		}
		if state.Session.DefaultChat == nil {
			return errors.New("the session has no chat")
		}
		s.state, chat = *state.Session, *state.Session.DefaultChat
		return nil
	}, func(action types.StateAction) *session {
		ahp.ApplyActionToSession(&s.state, action)
		s.noteUse()
		return s
	})
	if err != nil {
		return err
	}
	return a.follow(ctx, client, clientID, chat, func(state types.SnapshotState) error {
		if state.Chat == nil {
			return errors.New("the host sent no chat")
		}
		s.chat = *state.Chat
		s.noteUse()
		s.rebuild(true)
		s.publish()
		return nil
	}, func(action types.StateAction) *session {
		if _, cut := action.Value.(*types.ChatTruncatedAction); cut && !s.resending {
			s.resending = true
			a.work.Go(func() { a.resent(s) })
		}
		if s.apply(action) {
			return s
		}
		return nil
	})
}

// resent shows a chat the host sent again.
func (a *Agent) resent(s *session) {
	select {
	case <-time.After(resendTime):
	case <-a.ctx.Done():
	}
	a.mu.Lock()
	s.resending = false
	s.rebuild(true)
	s.publish()
	a.mu.Unlock()
	a.changed(s)
}

func (a *Agent) discardOthers(id string) {
	a.mu.Lock()
	var others []*session
	for _, s := range a.sessions {
		if s.id != id {
			others = append(others, s)
		}
	}
	a.mu.Unlock()
	for _, s := range others {
		a.work.Go(func() { a.discardUnused(a.ctx, s) })
	}
}

// discardUnused deletes a session this side made and never used.
func (a *Agent) discardUnused(ctx context.Context, s *session) {
	a.mu.Lock()
	unused := s.unused && s.gone == nil
	a.mu.Unlock()
	if unused {
		_ = a.DeleteSession(ctx, s.id)
	}
}

func (a *Agent) DeleteSession(ctx context.Context, id string) error {
	a.mu.Lock()
	resource := a.known[id]
	if s := a.sessions[id]; s != nil {
		resource = s.resource
	}
	a.mu.Unlock()
	if resource == "" {
		return code.ErrSessionNotFound
	}
	if err := a.request(ctx, "disposeSession", types.DisposeSessionParams{Channel: resource}, nil); err != nil {
		return err
	}
	a.mu.Lock()
	delete(a.sessions, id)
	delete(a.known, id)
	a.mu.Unlock()
	return nil
}

func (a *Agent) session(id string) *session {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.sessions[id]
}

// read runs fn on a session's state, or returns the zero value without one.
func read[T any](a *Agent, id string, fn func(*session) T) T {
	a.mu.Lock()
	defer a.mu.Unlock()
	if s := a.sessions[id]; s != nil {
		return fn(s)
	}
	var zero T
	return zero
}

// Commands also looks for changes, which it reports as a session update.
func (a *Agent) Commands(id string) []code.Command {
	s := a.session(id)
	if s == nil {
		return nil
	}
	a.refreshCommands(s)
	return read(a, id, func(s *session) []code.Command { return slices.Clone(s.commands) })
}

func (a *Agent) refreshCommands(s *session) {
	a.mu.Lock()
	due := !s.commandsPending && time.Since(s.commandsAt) > 2*time.Second && a.ctx.Err() == nil
	s.commandsPending = s.commandsPending || due
	chat := s.chat.Resource
	a.mu.Unlock()
	if !due {
		return
	}
	a.work.Go(func() {
		var result types.CompletionsResult
		err := a.request(a.ctx, "completions", types.CompletionsParams{Channel: chat, Kind: types.CompletionItemKindUserMessage, Text: "/", Offset: 1, Meta: a.promptMeta()}, &result)
		var commands []code.Command
		for _, item := range result.Items {
			attachment, ok := item.Attachment.Value.(*types.SimpleMessageAttachment)
			if !ok {
				continue
			}
			command := code.Command{Name: strings.TrimPrefix(item.InsertText, "/")}
			_ = json.Unmarshal(attachment.Meta["description"], &command.Description)
			_ = json.Unmarshal(attachment.Meta["argumentHint"], &command.InputHint)
			commands = append(commands, command)
		}
		a.mu.Lock()
		s.commandsPending, s.commandsAt = false, time.Now()
		updated := err == nil && !slices.Equal(s.commands, commands)
		if updated {
			s.commands = commands
		}
		a.mu.Unlock()
		if updated {
			a.changed(s)
		}
	})
}
