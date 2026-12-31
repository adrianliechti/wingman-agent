package acptest

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/adrianliechti/wingman-agent/internal/testenv"
	"github.com/adrianliechti/wingman-agent/pkg/acp"
)

// LoginPrompt has a backend of RunLogin refuse the turn because the user has
// not logged in.
const LoginPrompt = "ACP_CONTRACT_LOGIN"

// session is one started session of an initialized agent.
type session struct {
	*harness
	caps acp.SessionCapabilities
	init acp.InitializeResponse
	ctx  context.Context
	id   acp.SessionId
	cwd  string
}

func startSession(t *testing.T, factory Factory) *session {
	t.Helper()
	h := newHarness(t, factory)
	init := initialize(t, h)
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	t.Cleanup(cancel)
	s := &session{harness: h, caps: sessionCapabilities(init), init: init, ctx: ctx, cwd: t.TempDir()}
	created, err := h.conn.NewSession(ctx, acp.NewSessionRequest{Cwd: s.cwd})
	if err != nil {
		t.Fatalf("session/new: %v", err)
	}
	s.id = created.SessionId
	return s
}

func (s *session) request(text string) acp.PromptRequest {
	return acp.PromptRequest{SessionId: s.id, Prompt: []acp.ContentBlock{acp.TextBlock(text)}}
}

// completes runs a normal turn, which shows that the session still works.
func (s *session) completes(t *testing.T, when string) {
	t.Helper()
	result, err := s.conn.Prompt(s.ctx, s.request(NormalPrompt), nil)
	if err != nil || result.StopReason != acp.StopReasonEndTurn {
		t.Fatalf("prompt %s = %q, %v", when, result.StopReason, err)
	}
}

type promptOutcome struct {
	result acp.TurnResult
	err    error
}

// block starts a turn that only ends when it is cancelled.
func (s *session) block(t *testing.T) <-chan promptOutcome {
	t.Helper()
	done := make(chan promptOutcome, 1)
	go func() {
		result, err := s.conn.Prompt(s.ctx, s.request(CancelPrompt), nil)
		done <- promptOutcome{result, err}
	}()
	if !s.client.waitForText(s.ctx, CancelText) {
		t.Fatalf("timed out waiting for %q", CancelText)
	}
	return done
}

func (s *session) cancelled(t *testing.T, done <-chan promptOutcome) {
	t.Helper()
	select {
	case got := <-done:
		if got.err != nil || got.result.StopReason != acp.StopReasonCancelled {
			t.Fatalf("interrupted turn = %q, %v; want cancelled", got.result.StopReason, got.err)
		}
	case <-s.ctx.Done():
		t.Fatal("the interrupted turn did not end")
	}
}

// Retrying a lost acknowledgement must neither steer the live turn nor
// add a second prompt to run once that turn has finished.
func testRetryDuringTurnContract(t *testing.T, factory Factory) {
	testenv.WingmanHome(t)
	s := startSession(t, factory)
	p := s.request(CancelPrompt)
	key := uuid.NewString()
	p.IdempotencyKey = &key
	first, err := s.conn.SendPrompt(s.ctx, p)
	if err != nil || !s.client.waitForText(s.ctx, CancelText) {
		t.Fatalf("start blocking prompt: %v, %v", err, s.ctx.Err())
	}
	retry := func() {
		t.Helper()
		ack, err := s.conn.SendPrompt(s.ctx, p)
		if err != nil || ack.MessageId != first.MessageId {
			t.Fatalf("retry = %q, %v, want %q", ack.MessageId, err, first.MessageId)
		}
	}
	retry()
	if err := s.conn.Cancel(s.ctx, acp.CancelNotification{SessionId: s.id}); err != nil {
		t.Fatal(err)
	}
	if !s.client.waitForIdle(s.ctx, s.id, 1) {
		t.Fatal("the original turn did not end")
	}
	retry()
	last, err := s.conn.SendPrompt(s.ctx, s.request(NormalPrompt))
	if err != nil || !s.client.waitForIdle(s.ctx, s.id, 2) {
		t.Fatalf("fresh prompt after retries: %v, %v", err, s.ctx.Err())
	}
	validateTurns(t, s.client.snapshot(), []acp.MessageId{first.MessageId, last.MessageId}, []acp.StopReason{acp.StopReasonCancelled, acp.StopReasonEndTurn})
}

// Two windows can submit the same client-generated key. One session's
// receipt, running turn and cancellation must not reach the other session.
func testConcurrentSessionsContract(t *testing.T, factory Factory) {
	testenv.WingmanHome(t)
	s := startSession(t, factory)
	other, err := s.conn.NewSession(s.ctx, acp.NewSessionRequest{Cwd: t.TempDir()})
	if err != nil || other.SessionId == s.id {
		t.Fatalf("second session = %q, %v", other.SessionId, err)
	}
	key := uuid.NewString()
	p := s.request(CancelPrompt)
	p.IdempotencyKey = &key
	first, err := s.conn.SendPrompt(s.ctx, p)
	if err != nil || !s.client.waitForText(s.ctx, CancelText) {
		t.Fatalf("start first session: %v, %v", err, s.ctx.Err())
	}
	q := s.request(NormalPrompt)
	q.SessionId, q.IdempotencyKey = other.SessionId, &key
	second, err := s.conn.SendPrompt(s.ctx, q)
	if err != nil || !s.client.waitForIdle(s.ctx, other.SessionId, 1) {
		t.Fatalf("second session blocked behind first: %v, %v", err, s.ctx.Err())
	}
	if err := s.conn.Cancel(s.ctx, acp.CancelNotification{SessionId: s.id}); err != nil {
		t.Fatal(err)
	}
	if !s.client.waitForIdle(s.ctx, s.id, 1) {
		t.Fatal("first session did not cancel")
	}
	updates := s.client.snapshot()
	a, b := updatesForSession(updates, s.id), updatesForSession(updates, other.SessionId)
	validateTurns(t, a, []acp.MessageId{first.MessageId}, []acp.StopReason{acp.StopReasonCancelled})
	validateTurns(t, b, []acp.MessageId{second.MessageId}, []acp.StopReason{acp.StopReasonEndTurn})
	if containsText(a, NormalText) || !containsText(b, NormalText) || containsText(b, CancelText) {
		t.Fatal("session output was missing or crossed between sessions")
	}
}

func testAuthContract(t *testing.T, factory Factory) {
	h := newHarness(t, factory)
	init := initialize(t, h)
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	var refused *acp.RequestError
	if _, err := h.conn.Login(ctx, acp.LoginRequest{MethodId: "acp-contract-bogus-method"}); !errors.As(err, &refused) || refused.Code != acp.CodeInvalidParams {
		t.Fatalf("auth/login with a method that is not advertised = %v, want invalid params", err)
	}
	status, err := h.conn.AuthStatus(ctx, acp.AuthStatusRequest{})
	if advertised := init.Capabilities.Auth != nil && init.Capabilities.Auth.Status != nil; !advertised {
		if err == nil {
			t.Fatal("auth/status succeeded without being advertised")
		}
		return
	}
	if err != nil {
		t.Fatalf("auth/status advertised but failed: %v", err)
	}
	if (status.State == acp.AuthStateAuthenticated) != (len(status.Accounts) > 0) {
		t.Fatalf("auth/status %q with accounts %+v", status.State, status.Accounts)
	}
	for _, account := range status.Accounts {
		if account.Label == "" {
			t.Fatalf("account without a label: %+v", account)
		}
	}
}

// RunLogin tests an agent whose backend refuses LoginPrompt for want of a
// login: the client learns that a login is needed and which there are, and
// the session goes on once the user has logged in.
func RunLogin(t *testing.T, factory Factory) {
	t.Helper()
	s := startSession(t, factory)
	if len(s.init.AuthMethods) == 0 {
		t.Fatal("no login is offered")
	}
	_, err := s.conn.Prompt(s.ctx, s.request(LoginPrompt), nil)
	var refused *acp.RequestError
	if !errors.As(err, &refused) || refused.Code != acp.CodeAuthRequired {
		t.Fatalf("refused prompt = %v, want auth required", err)
	}
	s.completes(t, "after the login")
}

// An ID the agent never gave out, one that names a path among them, is no
// session, whatever is asked of it.
func testUnknownSessionContract(t *testing.T, factory Factory) {
	s := startSession(t, factory)
	outside := filepath.Join(s.cwd, "outside")
	if err := os.WriteFile(outside+".jsonl", []byte("{}\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	for _, id := range []acp.SessionId{
		"5a1c8a5e-0000-4000-8000-000000000000",
		acp.SessionId(outside),
		"../outside",
		`..\outside`,
		"__proto__",
	} {
		calls := map[string]func() error{
			"session/prompt": func() error {
				_, err := s.conn.SendPrompt(s.ctx, acp.PromptRequest{SessionId: id, Prompt: []acp.ContentBlock{acp.TextBlock(NormalPrompt)}})
				return err
			},
			"session/resume": func() error {
				_, err := s.conn.ResumeSession(s.ctx, acp.ResumeSessionRequest{SessionId: id, Cwd: s.cwd})
				return err
			},
		}
		if s.caps.Fork != nil {
			calls["session/fork"] = func() error {
				_, err := s.conn.ForkSession(s.ctx, acp.ForkSessionRequest{SessionId: id, Cwd: s.cwd})
				return err
			}
		}
		if s.caps.Options != nil {
			calls["session/options"] = func() error {
				_, err := s.conn.SessionOptions(s.ctx, acp.SessionOptionsRequest{Cwd: s.cwd, SessionId: &id})
				return err
			}
		}
		for method, call := range calls {
			if err := call(); err == nil {
				t.Errorf("%s accepted the unknown session %q", method, id)
			}
		}
		if s.caps.Delete != nil {
			// Deleting what is not there may succeed; it must not delete a file.
			_, _ = s.conn.DeleteSession(s.ctx, acp.DeleteSessionRequest{SessionId: id})
		}
	}
	if _, err := os.Stat(outside + ".jsonl"); err != nil {
		t.Errorf("a session ID reached a file outside the agent's store: %v", err)
	}
	s.completes(t, "after requests for unknown sessions")
}

// A resume that is refused leaves the active session as it was.
func testFailedResumeContract(t *testing.T, factory Factory) {
	s := startSession(t, factory)
	s.completes(t, "before the resume")
	if _, err := s.conn.ResumeSession(s.ctx, acp.ResumeSessionRequest{SessionId: s.id, Cwd: "relative"}); err == nil {
		t.Fatal("session/resume accepted a relative cwd")
	}
	s.completes(t, "after a refused resume")
}

// A client may resume a session while its turn runs, such as in a second
// window. The turn goes on and can still be cancelled.
func testResumeDuringTurnContract(t *testing.T, factory Factory) {
	s := startSession(t, factory)
	done := s.block(t)
	// An agent may refuse this; it may not drop the turn.
	_, resumeErr := s.conn.ResumeSession(s.ctx, acp.ResumeSessionRequest{SessionId: s.id, Cwd: s.cwd})
	select {
	case got := <-done:
		t.Fatalf("resuming (%v) ended the running turn: %q, %v", resumeErr, got.result.StopReason, got.err)
	case <-time.After(50 * time.Millisecond):
	}
	if err := s.conn.Cancel(s.ctx, acp.CancelNotification{SessionId: s.id}); err != nil {
		t.Fatalf("session/cancel: %v", err)
	}
	s.cancelled(t, done)
	s.completes(t, "after a resume during a turn")
}

// Closing a session ends its turn, and the prompt still gets its answer.
func testCloseDuringTurnContract(t *testing.T, factory Factory) {
	s := startSession(t, factory)
	done := s.block(t)
	if _, err := s.conn.CloseSession(s.ctx, acp.CloseSessionRequest{SessionId: s.id}); err != nil {
		t.Fatalf("session/close: %v", err)
	}
	s.cancelled(t, done)
	if _, err := s.conn.SendPrompt(s.ctx, s.request(NormalPrompt)); err == nil {
		t.Fatal("closed session still accepted a prompt")
	}
}

func testListContract(t *testing.T, factory Factory) {
	s := startSession(t, factory)
	s.completes(t, "before session/list")
	for name, request := range map[string]acp.ListSessionsRequest{
		"an unknown cursor": {Cursor: new("acp-contract-bogus-cursor")},
		"a relative cwd":    {Cwd: new("relative")},
	} {
		var refused *acp.RequestError
		if _, err := s.conn.ListSessions(s.ctx, request); !errors.As(err, &refused) || refused.Code != acp.CodeInvalidParams {
			t.Errorf("session/list with %s = %v, want invalid params", name, err)
		}
	}
	listed := func(cwd string) bool {
		t.Helper()
		response, err := s.conn.ListSessions(s.ctx, acp.ListSessionsRequest{Cwd: &cwd})
		if err != nil {
			t.Fatalf("session/list of %s: %v", cwd, err)
		}
		return slices.ContainsFunc(response.Sessions, func(info acp.SessionInfo) bool { return info.SessionId == s.id })
	}
	if !listed(s.cwd) {
		t.Error("session/list of its folder leaves the session out")
	}
	if listed(t.TempDir()) {
		t.Error("session/list of another folder has the session")
	}
}
