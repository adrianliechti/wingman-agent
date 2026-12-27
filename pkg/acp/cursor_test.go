package acp_test

import (
	"context"
	"encoding/json"
	"slices"
	"strings"
	"testing"

	"github.com/adrianliechti/wingman-agent/pkg/acp"
)

type storedHistoryAgent struct{ versionedAgent }

func (*storedHistoryAgent) ResolveForkCursor(_ context.Context, id acp.SessionId, _, cursor string) (string, error) {
	for _, point := range []string{"first", "last"} {
		if acp.ForkCursorID(id, point) == cursor {
			return point, nil
		}
	}
	return "", nil
}

func TestForkFromSavedCursorAfterReconnectWithoutResuming(t *testing.T) {
	forks := make(chan string, 1)
	connect := func() *v2Peer {
		a := &storedHistoryAgent{}
		a.fork = func(_ context.Context, r acp.ForkSessionRequest) (acp.ForkSessionResponse, error) {
			forks <- r.ForkPoint
			return acp.ForkSessionResponse{SessionId: "child"}, nil
		}
		a.replay = func(ctx context.Context, r acp.ResumeSessionRequest) (acp.ResumeSessionResponse, error) {
			for _, point := range []string{"first", "last"} {
				u := acp.UpdateAgentMessageText(point)
				u.AgentMessageChunk.MessageId = acp.MessageId(point)
				if err := acp.Notify(ctx, a.conn, r.SessionId, u); err != nil {
					return acp.ResumeSessionResponse{}, err
				}
				acp.ReplayForkPoint(ctx, a.conn, r.SessionId, point)
			}
			return acp.ResumeSessionResponse{ForkPoint: "last"}, nil
		}
		peer := newV2Peer(t, a)
		peer.call(t, "initialize", map[string]any{"protocolVersion": 2, "info": map[string]string{"name": "client", "version": "1"}})
		return peer
	}
	cwd := t.TempDir()
	replay := func(peer *v2Peer) []string {
		peer.call(t, "session/resume", map[string]any{"cwd": cwd, "sessionId": "s", "replayFrom": map[string]string{"type": "start"}})
		var ids []string
		for _, u := range peer.snapshot() {
			if u["sessionUpdate"] == "cursor_update" {
				ids = append(ids, u["cursorId"].(string))
			}
		}
		return ids
	}
	before := replay(connect())
	if len(before) != 2 {
		t.Fatalf("replayed %d cursors", len(before))
	}
	peer := connect()
	fork := map[string]any{"sessionId": "s", "cwd": cwd, "cursorId": acp.ForkCursorID("other", "first")}
	if code := peer.code(t, "session/fork", fork); code != acp.CodeInvalidParams {
		t.Fatalf("cross-session cursor code=%d", code)
	}
	fork["cursorId"] = before[0]
	peer.call(t, "session/fork", fork)
	if point := <-forks; point != "first" {
		t.Fatalf("fork point=%q", point)
	}
	if after := replay(peer); !slices.Equal(before, after) {
		t.Fatalf("cursors changed across connections: %v vs %v", before, after)
	}
}

func TestV2ForkCursorsFollowRetainedHistory(t *testing.T) {
	for _, name := range []string{"tip only", "native history", "stale history"} {
		t.Run(name, func(t *testing.T) {
			native := name != "tip only"
			a := &versionedAgent{model: "one"}
			emit := func(ctx context.Context, id string) error {
				u := acp.UpdateAgentMessageText(id)
				u.AgentMessageChunk.MessageId = acp.MessageId(id)
				return a.conn.SessionUpdate(ctx, acp.SessionNotification{SessionId: "s", Update: u})
			}
			point := func(id string) string {
				if name == "stale history" {
					return "private-first" // the saved transcript has not caught up
				}
				if native {
					return "private-" + id
				}
				return ""
			}
			a.prompt = func(ctx context.Context, p acp.PromptRequest) (acp.TurnResult, error) {
				id := p.Prompt[0].Text.Text
				return acp.TurnResult{StopReason: acp.StopReasonEndTurn, ForkPoint: point(id)}, emit(ctx, id)
			}
			a.replay = func(ctx context.Context, _ acp.ResumeSessionRequest) (acp.ResumeSessionResponse, error) {
				for _, id := range []string{"first", "last"} {
					if err := emit(ctx, id); err != nil {
						return acp.ResumeSessionResponse{}, err
					}
					acp.ReplayForkPoint(ctx, a.conn, "s", point(id))
				}
				return acp.ResumeSessionResponse{ConfigOptions: a.options(), ForkPoint: point("last")}, nil
			}
			fork := make(chan acp.ForkSessionRequest, 1)
			a.fork = func(_ context.Context, p acp.ForkSessionRequest) (acp.ForkSessionResponse, error) {
				fork <- p
				return acp.ForkSessionResponse{SessionId: "child"}, nil
			}
			peer := newV2Peer(t, a)
			peer.initialize(t)
			var cursors []string
			for i, text := range []string{"first", "last"} {
				peer.call(t, "session/prompt", textPrompt(text))
				history := peer.awaitIdle(t, i+1)
				u := history[len(history)-2]
				cursor, _ := u["cursorId"].(string)
				if cursor == "" || u["anchor"].(map[string]any)["messageId"] != text || u["capabilities"].(map[string]any)["fork"] == nil {
					t.Fatalf("cursor = %v", u)
				}
				cursors = append(cursors, cursor)
			}
			if cursors[0] == cursors[1] {
				t.Fatal("a cursor moved to a different position")
			}
			before := peer.snapshot()
			retired := slices.ContainsFunc(before, func(u map[string]any) bool {
				v, ok := u["capabilities"]
				return u["cursorId"] == cursors[0] && ok && v == nil
			})
			if retired == native {
				t.Fatalf("unexpected retirement = %v", retired)
			}
			cwd := t.TempDir()
			peer.call(t, "session/resume", map[string]any{"cwd": cwd, "sessionId": "s", "replayFrom": map[string]string{"type": "start"}})
			var seen []string
			for _, u := range peer.snapshot()[len(before):] {
				if u["sessionUpdate"] == "replay_complete" {
					break
				}
				if u["sessionUpdate"] == "cursor_update" {
					if u["cursorId"] == cursors[0] && u["anchor"].(map[string]any)["messageId"] != "first" {
						t.Fatalf("original cursor moved during replay: %v", u)
					}
					seen = append(seen, u["cursorId"].(string))
				}
			}
			want := cursors
			if !native {
				want = cursors[1:]
			}
			if !slices.Equal(seen, want) {
				t.Fatalf("replayed cursors = %q, want %q", seen, want)
			}
			if b, _ := json.Marshal(peer.snapshot()); strings.Contains(string(b), "private-") {
				t.Fatal("native position leaked onto the wire")
			}
			params := map[string]any{"cwd": cwd, "sessionId": "other", "cursorId": cursors[0]}
			if code := peer.code(t, "session/fork", params); code != acp.CodeInvalidParams {
				t.Fatalf("cross-session cursor: %d", code)
			}
			params["sessionId"] = "s"
			if !native {
				if code := peer.code(t, "session/fork", params); code != acp.CodeInvalidParams {
					t.Fatalf("retired cursor: %d", code)
				}
				params["cursorId"] = cursors[1]
			}
			peer.call(t, "session/fork", params)
			if p := <-fork; p.ForkPoint != point("first") {
				t.Fatalf("forked at %q", p.ForkPoint)
			}
		})
	}
}
