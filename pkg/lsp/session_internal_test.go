package lsp

import (
	"context"
	"errors"
	"net"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/adrianliechti/wingman-agent/pkg/fileuri"
	"go.lsp.dev/jsonrpc2"
	"go.lsp.dev/protocol"
	lspuri "go.lsp.dev/uri"
)

type initializationRecorder struct {
	protocol.UnimplementedServer
	params *protocol.InitializeParams
}

func (r *initializationRecorder) Initialize(_ context.Context, params *protocol.InitializeParams) (*protocol.InitializeResult, error) {
	r.params = params
	return &protocol.InitializeResult{}, nil
}

func (*initializationRecorder) Initialized(context.Context, *protocol.InitializedParams) error {
	return nil
}

func TestInitializationAndWorkspaceRequestsUseTheSameProjectURI(t *testing.T) {
	root := filepath.Join(t.TempDir(), "project with spaces")
	uri := fileuri.FromPath(root)
	rpc := &initializationRecorder{}
	session := &Session{root: root, rpc: rpc}
	if err := session.initialize(t.Context()); err != nil {
		t.Fatal(err)
	}
	folders, set := rpc.params.WorkspaceFolders.Get()
	// The protocol URI is vscode-canonical (file:///c%3A/... on Windows).
	if !set || len(folders) != 1 || folders[0].URI != lspuri.MustParse(uri) || folders[0].Name != "project with spaces" {
		t.Fatalf("initial workspace folders = %+v (set=%v)", folders, set)
	}
	if capability := rpc.params.Capabilities.Workspace.WorkspaceFolders; capability == nil || !*capability {
		t.Fatal("workspace folder support was not advertised")
	}
	response, err := (&sessionClient{session: session}).WorkspaceFolders(t.Context())
	if err != nil || !reflect.DeepEqual(response, folders) {
		t.Fatalf("workspace folder request = %+v, %v", response, err)
	}
}

func TestCapabilityEnabledHandlesBooleanOrOptions(t *testing.T) {
	if CapabilityEnabled(nil) || CapabilityEnabled(protocol.Boolean(false)) || CapabilityEnabled(false) {
		t.Fatal("disabled capability reported as enabled")
	}
	if !CapabilityEnabled(protocol.Boolean(true)) || !CapabilityEnabled(true) || !CapabilityEnabled(&protocol.HoverOptions{}) {
		t.Fatal("enabled capability reported as disabled")
	}
}

func TestDocumentSyncPolicyAndIncrementalChange(t *testing.T) {
	includeText := true
	openClose := true
	incremental := protocol.TextDocumentSyncKindIncremental
	session := &Session{capabilities: protocol.ServerCapabilities{
		TextDocumentSync: &protocol.TextDocumentSyncOptions{
			OpenClose: &openClose,
			Change:    &incremental,
			Save:      &protocol.SaveOptions{IncludeText: &includeText},
		},
	}}
	policy := session.documentSyncPolicy()
	if !policy.openClose || policy.change != incremental || !policy.save || !policy.includeText {
		t.Fatalf("policy = %+v", policy)
	}

	changes := documentChanges(incremental, "first\n😀x", "replacement")
	if len(changes) != 1 {
		t.Fatalf("changes = %#v", changes)
	}
	change, ok := changes[0].(*protocol.TextDocumentContentChangePartial)
	if !ok || change.Range.End.Line != 1 || change.Range.End.Character != 3 || change.Text != "replacement" {
		t.Fatalf("incremental change = %#v", changes[0])
	}
}

func TestRequestSnapshotsNeverRewindEditorDocuments(t *testing.T) {
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "main.go")
	session := &Session{documents: map[string]*document{}}
	content := func() string {
		t.Helper()
		value, _ := session.DocumentContent(path)
		return value
	}
	if _, err := session.SyncRequestDocument(ctx, path, "request 1"); err != nil || content() != "request 1" {
		t.Fatalf("request snapshot of an unowned document: %q, %v", content(), err)
	}
	if _, err := session.SyncEditorDocument(ctx, path, "editor 2", false); err != nil {
		t.Fatal(err)
	}
	// A request captured before the editor's newer change must not replace it.
	if _, err := session.SyncRequestDocument(ctx, path, "request 1"); err != nil || content() != "editor 2" {
		t.Fatalf("request snapshot rewound the editor document: %q, %v", content(), err)
	}
	if err := session.CloseDocument(ctx, path); err != nil {
		t.Fatal(err)
	}
	if _, err := session.SyncRequestDocument(ctx, path, "request 3"); err != nil || content() != "request 3" {
		t.Fatalf("closed document kept editor ownership: %q, %v", content(), err)
	}
}

func TestFilesChangedRefreshesDiskDocumentsButNotEditors(t *testing.T) {
	ctx := context.Background()
	root := t.TempDir()
	disk, editor := filepath.Join(root, "disk.go"), filepath.Join(root, "editor.go")
	for _, path := range []string{disk, editor} {
		if err := os.WriteFile(path, []byte("one\n"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	session := &Session{documents: map[string]*document{}}
	if _, err := session.OpenDocument(ctx, disk); err != nil {
		t.Fatal(err)
	}
	if _, err := session.SyncEditorDocument(ctx, editor, "one\n", true); err != nil {
		t.Fatal(err)
	}
	for _, path := range []string{disk, editor} {
		if err := os.WriteFile(path, []byte("two\n"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	changed := []FileChange{{Path: disk, Type: protocol.FileChangeTypeChanged}, {Path: editor, Type: protocol.FileChangeTypeChanged}}
	if err := session.FilesChanged(ctx, changed); err != nil {
		t.Fatal(err)
	}
	if content, _ := session.DocumentContent(disk); content != "two\n" {
		t.Fatalf("disk-backed document stayed stale: %q", content)
	}
	if content, _ := session.DocumentContent(editor); content != "one\n" {
		t.Fatalf("editor-owned document was replaced from disk: %q", content)
	}
	if _, err := session.OpenDocument(ctx, editor); err != nil {
		t.Fatal(err)
	}
	if content, _ := session.DocumentContent(editor); content != "one\n" {
		t.Fatalf("disk request replaced saved editor: %q", content)
	}
	deleted := []FileChange{{Path: disk, Type: protocol.FileChangeTypeDeleted}}
	if err := session.FilesChanged(ctx, deleted); err != nil {
		t.Fatal(err)
	}
	if _, open := session.DocumentContent(disk); !open {
		t.Fatal("queued deletion closed a file already replaced on disk")
	}
	if err := os.Remove(disk); err != nil {
		t.Fatal(err)
	}
	if err := session.FilesChanged(ctx, deleted); err != nil {
		t.Fatal(err)
	}
	if _, open := session.DocumentContent(disk); open {
		t.Fatal("deleted file stayed open")
	}
}

type watchedFilesRecorder struct {
	protocol.UnimplementedServer
	events []protocol.FileEvent
}

func (r *watchedFilesRecorder) DidChangeWatchedFiles(_ context.Context, params *protocol.DidChangeWatchedFilesParams) error {
	r.events = append(r.events, params.Changes...)
	return nil
}

func TestFilesChangedReportsRegisteredWatchers(t *testing.T) {
	ctx := context.Background()
	root := t.TempDir()
	rpc := &watchedFilesRecorder{}
	session := &Session{root: root, rpc: rpc, documents: map[string]*document{}}
	client := &sessionClient{session: session}
	register := func(id, options string) {
		t.Helper()
		if err := client.RegisterCapability(ctx, &protocol.RegistrationParams{Registrations: []protocol.Registration{{ID: id, Method: "workspace/didChangeWatchedFiles", RegisterOptions: protocol.LSPAny(options)}}}); err != nil {
			t.Fatal(err)
		}
	}
	register("go", `{"watchers":[{"globPattern":"**/*.go"}]}`)
	if err := client.UnregisterCapability(ctx, &protocol.UnregistrationParams{Unregisterations: []protocol.Unregistration{{ID: "go", Method: "textDocument/hover"}}}); err != nil {
		t.Fatal(err)
	}
	register("mod", `{"watchers":[{"globPattern":{"baseUri":"`+fileuri.FromPath(root)+`","pattern":"go.mod"},"kind":4}]}`)
	path := func(name string) string { return filepath.Join(root, name) }
	changes := []FileChange{
		{Path: path("pkg/main.go"), Type: protocol.FileChangeTypeCreated},
		{Path: path("notes.txt"), Type: protocol.FileChangeTypeChanged},
		{Path: path("go.mod"), Type: protocol.FileChangeTypeChanged},
		{Path: path("go.mod"), Type: protocol.FileChangeTypeDeleted},
	}
	if err := session.FilesChanged(ctx, changes); err != nil {
		t.Fatal(err)
	}
	if len(rpc.events) != 2 || rpc.events[0].URI != lspuri.MustParse(fileuri.FromPath(path("pkg/main.go"))) || rpc.events[1].Type != protocol.FileChangeTypeDeleted {
		t.Fatalf("events = %+v, want the .go creation and the go.mod deletion", rpc.events)
	}
	if err := client.UnregisterCapability(ctx, &protocol.UnregistrationParams{Unregisterations: []protocol.Unregistration{{ID: "go", Method: "workspace/didChangeWatchedFiles"}}}); err != nil {
		t.Fatal(err)
	}
	rpc.events = nil
	if err := session.FilesChanged(ctx, changes[:1]); err != nil || len(rpc.events) != 0 {
		t.Fatalf("unregistered watcher still reported %+v, %v", rpc.events, err)
	}
}

func TestCommandEditsReportTheClientsDecision(t *testing.T) {
	ctx := context.Background()
	root := t.TempDir()
	session := &Session{root: root}
	client := &sessionClient{session: session}
	edit := func(path string) *protocol.ApplyWorkspaceEditParams {
		return &protocol.ApplyWorkspaceEditParams{Edit: protocol.WorkspaceEdit{Changes: map[lspuri.URI][]protocol.TextEdit{
			lspuri.MustParse(fileuri.FromPath(path)): {{NewText: "x"}},
		}}}
	}
	inside := edit(filepath.Join(root, "main.go"))
	if result, _ := client.ApplyEdit(ctx, inside); result.Applied {
		t.Fatal("an edit outside a command was applied")
	}
	decisions := []bool{}
	accept := false
	session.applyEdit = func(CommandWorkspaceEdit) bool {
		decisions = append(decisions, accept)
		return accept
	}
	if result, _ := client.ApplyEdit(ctx, inside); result.Applied || result.FailureReason == nil {
		t.Fatalf("a declined edit was reported as applied: %+v", result)
	}
	accept = true
	if result, _ := client.ApplyEdit(ctx, inside); !result.Applied {
		t.Fatalf("an accepted edit was reported as declined: %+v", result)
	}
	if result, _ := client.ApplyEdit(ctx, edit(filepath.Join(filepath.Dir(root), "outside.go"))); result.Applied || len(decisions) != 2 {
		t.Fatalf("an edit outside the workspace reached the client: %+v, %d decisions", result, len(decisions))
	}
}

func TestCommandEditReviewDoesNotBlockTheServersMessages(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	root := t.TempDir()
	hostSide, serverSide := net.Pipe()
	session := &Session{root: root, documents: map[string]*document{}}
	_, conn, _ := protocol.NewClient(ctx, &sessionClient{session: session}, jsonrpc2.NewStream(hostSide))
	defer conn.Close()
	server := jsonrpc2.NewConn(jsonrpc2.NewStream(serverSide))
	server.Go(ctx, jsonrpc2.MethodNotFoundHandler)
	defer server.Close()

	review := make(chan bool)
	defer close(review) // conn.Close waits for the review.
	reviewing := make(chan struct{})
	session.applyEdit = func(CommandWorkspaceEdit) bool {
		close(reviewing)
		return <-review
	}
	uri := fileuri.FromPath(filepath.Join(root, "main.go"))
	applied := make(chan protocol.ApplyWorkspaceEditResult, 1)
	go func() {
		var result protocol.ApplyWorkspaceEditResult
		_, _ = server.Call(ctx, "workspace/applyEdit", protocol.ApplyWorkspaceEditParams{Edit: protocol.WorkspaceEdit{Changes: map[lspuri.URI][]protocol.TextEdit{lspuri.MustParse(uri): {{NewText: "x"}}}}}, &result)
		applied <- result
	}()
	select {
	case <-reviewing:
	case result := <-applied:
		t.Fatalf("the edit was answered without a review: %+v", result)
	}
	if err := server.Notify(ctx, "textDocument/publishDiagnostics", protocol.PublishDiagnosticsParams{URI: lspuri.MustParse(uri), Diagnostics: []protocol.Diagnostic{{Message: protocol.String("pending review")}}}); err != nil {
		t.Fatal(err)
	}
	for {
		session.mu.Lock()
		published := session.documents[uri] != nil && session.documents[uri].published
		session.mu.Unlock()
		if published {
			break
		}
		select {
		case <-ctx.Done():
			t.Fatal("diagnostics waited for the edit review")
		case <-time.After(10 * time.Millisecond):
		}
	}
	review <- true
	if result := <-applied; !result.Applied {
		t.Fatalf("reviewed edit = %+v, want applied", result)
	}
}

func TestOpenDocumentDoesNotReplaceDirtyEditorBuffer(t *testing.T) {
	root := t.TempDir()
	path := filepath.Join(root, "main.go")
	if err := os.WriteFile(path, []byte("disk\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	uri := fileuri.FromPath(path)
	session := &Session{documents: map[string]*document{
		uri: {opened: true, saved: false, content: "editor\n"},
	}}
	got, err := session.OpenDocument(context.Background(), path)
	if err != nil || got != uri {
		t.Fatalf("OpenDocument() = %q, %v", got, err)
	}
	if content, ok := session.DocumentContent(path); !ok || content != "editor\n" {
		t.Fatalf("content = %q, %v", content, ok)
	}
}

type editDiagnosticServer struct {
	protocol.UnimplementedServer
	duringPull func()
}

func (s editDiagnosticServer) Diagnostic(context.Context, *protocol.DocumentDiagnosticParams) (protocol.DocumentDiagnosticReport, error) {
	s.duringPull()
	return &protocol.RelatedFullDocumentDiagnosticReport{FullDocumentDiagnosticReport: protocol.FullDocumentDiagnosticReport{
		Kind: "full", Items: []protocol.Diagnostic{{Message: protocol.String("draft error")}},
	}}, nil
}

func TestEditDiagnosticsDiscardReportWhenEditorChangesDuringPull(t *testing.T) {
	ctx := t.Context()
	path := filepath.Join(t.TempDir(), "main.go")
	const edited = "package main\n"
	if err := os.WriteFile(path, []byte(edited), 0o600); err != nil {
		t.Fatal(err)
	}
	for _, reopen := range []bool{false, true} {
		session := &Session{documents: map[string]*document{}, pullDiags: true}
		session.rpc = editDiagnosticServer{duringPull: func() {
			if _, err := session.SyncEditorDocument(ctx, path, "broken draft", false); err != nil {
				t.Fatal(err)
			}
			if reopen {
				if err := session.CloseDocument(ctx, path); err != nil {
					t.Fatal(err)
				}
			}
			// Restore the edited text before the old diagnostic reply arrives.
			if _, err := session.SyncEditorDocument(ctx, path, edited, false); err != nil {
				t.Fatal(err)
			}
		}}
		if got := session.DiagnosticsForEdit(ctx, path, edited, time.Second); len(got) != 0 {
			t.Errorf("reopen=%v: superseded diagnostic reached the edit: %v", reopen, got)
		}
	}
}

func TestSessionTracksWorkDoneProgress(t *testing.T) {
	session := &Session{}
	session.applyProgress("gradle", progressUpdate{Kind: "begin"})
	session.applyProgress("gradle", progressUpdate{Kind: "report"})
	if !session.Analyzing() {
		t.Fatal("session did not report active analysis")
	}
	session.applyProgress("gradle", progressUpdate{Kind: "end"})
	if session.Analyzing() {
		t.Fatal("completed progress remained active")
	}
}

func TestGetSessionStopsRestartingAfterRepeatedCrashes(t *testing.T) {
	root := t.TempDir()
	manager := newTestManager(root)
	manager.connect = func(context.Context, string, Server) (*Session, error) {
		return nil, errors.New("start failed")
	}
	path := filepath.Join(root, "main.go")
	key := testServer.Name

	// Each round simulates a session that started and then died.
	for attempt := 1; attempt <= defaultMaxRestarts; attempt++ {
		manager.sessions[key] = &sessionEntry{session: &Session{}}
		if _, err := manager.GetSession(context.Background(), path); err == nil {
			t.Fatalf("attempt %d: expected the restart to fail", attempt)
		}
		if manager.restarts[key] != attempt {
			t.Fatalf("attempt %d: restarts = %d, want %d", attempt, manager.restarts[key], attempt)
		}
	}

	manager.sessions[key] = &sessionEntry{session: &Session{}}
	_, err := manager.GetSession(context.Background(), path)
	if err == nil || !strings.Contains(err.Error(), "not restarting") {
		t.Fatalf("err = %v, want the restart cap to apply", err)
	}

	// The cap must survive the dead session being dropped from the map.
	if _, err := manager.GetSession(context.Background(), path); err == nil || !strings.Contains(err.Error(), "not restarting") {
		t.Fatalf("err = %v, want the restart cap to stay in effect", err)
	}
}

func TestRetryRPCReturnsLastTransientErrorWithoutAnotherDelay(t *testing.T) {
	previousDelay := retryBaseDelay
	retryBaseDelay = 0
	t.Cleanup(func() { retryBaseDelay = previousDelay })

	ctx, cancel := context.WithCancel(context.Background())
	want := &jsonrpc2.Error{Code: codeRequestCancelled, Message: "retry"}
	attempts := 0
	_, err := retryRPC(ctx, func() (struct{}, error) {
		attempts++
		if attempts == maxRetries {
			// Cancellation after the final response must not replace that response
			// while retryRPC waits for a retry it will never perform.
			cancel()
		}
		return struct{}{}, want
	})
	if !errors.Is(err, want) {
		t.Fatalf("retry error = %v, want final transient error %v", err, want)
	}
	if attempts != maxRetries {
		t.Fatalf("attempts = %d, want %d", attempts, maxRetries)
	}
}

func TestManagerCloseCancelsInFlightSessionStart(t *testing.T) {
	root := t.TempDir()
	manager := newTestManager(root)
	path := filepath.Join(root, "main.go")
	started := make(chan struct{})
	manager.connect = func(ctx context.Context, _ string, _ Server) (*Session, error) {
		close(started)
		<-ctx.Done()
		return nil, ctx.Err()
	}
	result := make(chan error, 1)
	go func() {
		_, err := manager.GetSession(context.Background(), path)
		result <- err
	}()

	select {
	case <-started:
	case <-time.After(time.Second):
		t.Fatal("session start did not begin")
	}
	manager.Close()

	select {
	case err := <-result:
		if err == nil || !strings.Contains(err.Error(), "manager is closed") {
			t.Fatalf("getSession error = %v, want manager closed", err)
		}
	case <-time.After(time.Second):
		t.Fatal("manager close left session startup blocked")
	}
}

func TestCancellingFirstCallerDoesNotCancelSharedSessionStart(t *testing.T) {
	root := t.TempDir()
	manager := newTestManager(root)
	path := filepath.Join(root, "main.go")
	t.Cleanup(manager.cancel)

	started := make(chan struct{})
	release := make(chan struct{})
	want := &Session{}
	want.alive.Store(true)
	manager.connect = func(ctx context.Context, _ string, _ Server) (*Session, error) {
		close(started)
		select {
		case <-release:
			return want, nil
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	}

	firstCtx, cancelFirst := context.WithCancel(context.Background())
	firstResult := make(chan error, 1)
	go func() {
		_, err := manager.GetSession(firstCtx, path)
		firstResult <- err
	}()

	select {
	case <-started:
	case <-time.After(time.Second):
		t.Fatal("session start did not begin")
	}
	cancelFirst()
	select {
	case err := <-firstResult:
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("first getSession error = %v, want context cancellation", err)
		}
	case <-time.After(time.Second):
		t.Fatal("cancelled caller remained blocked")
	}

	secondResult := make(chan struct {
		session *Session
		err     error
	}, 1)
	go func() {
		session, err := manager.GetSession(context.Background(), path)
		secondResult <- struct {
			session *Session
			err     error
		}{session: session, err: err}
	}()
	close(release)

	select {
	case result := <-secondResult:
		if result.err != nil || result.session != want {
			t.Fatalf("second getSession = %p, %v; want %p, nil", result.session, result.err, want)
		}
	case <-time.After(time.Second):
		t.Fatal("shared session start did not finish")
	}
}

// Servers on Windows write file:///c%3A/ for what is file:///C:/ here.
func TestDiagnosticsReachTheDocumentOfAWindowsPath(t *testing.T) {
	doc := &document{opened: true}
	session := &Session{documents: map[string]*document{fileuri.FromPath("C:/src/main.go"): doc}}
	params := &protocol.PublishDiagnosticsParams{URI: lspuri.MustParse("file:///c%3A/src/main.go"), Diagnostics: []protocol.Diagnostic{{}}}
	if err := (&sessionClient{session: session}).PublishDiagnostics(t.Context(), params); err != nil {
		t.Fatal(err)
	}
	if !doc.published || len(doc.wireDiagnostics) != 1 {
		t.Fatalf("documents = %+v", session.documents)
	}
}
