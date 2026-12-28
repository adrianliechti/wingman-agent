package remote

import (
	"encoding/json"
	"testing"

	types "github.com/microsoft/agent-host-protocol/clients/go/ahptypes"
)

// An unused session is deleted when another one opens.
func TestSessionThatIsSentAgainIsNotUnused(t *testing.T) {
	s := newSession("id", "ahp-session:/id")
	s.unused = true
	s.apply(types.StateAction{Value: &types.ChatTruncatedAction{}})
	if !s.unused {
		t.Fatal("used without a message")
	}
	s.resending = true
	s.apply(types.StateAction{Value: &types.ChatTurnStartedAction{TurnId: "turn", StartedAt: "2026-12-27T10:00:00Z", Message: types.Message{Text: "hello"}}})
	if s.chat.ActiveTurn == nil {
		t.Fatal("no turn started")
	}
	s.apply(types.StateAction{Value: &types.ChatTurnCompleteAction{TurnId: "turn"}})
	s.apply(types.StateAction{Value: &types.ChatTruncatedAction{}})
	if len(s.chat.Turns) != 0 || s.unused {
		t.Fatalf("%d turns, unused %v", len(s.chat.Turns), s.unused)
	}
}

func TestFaultyHostDoesNotEndTheProcess(t *testing.T) {
	s := newSession("id", "ahp-session:/id")
	apply := func(action types.StateAction) *session { s.apply(action); return s }
	if _, err := safely(apply, types.StateAction{Value: &types.ChatTurnStartedAction{TurnId: "turn", StartedAt: "soon"}}); err != nil {
		t.Fatal(err)
	}
	if _, err := safely(apply, types.StateAction{Value: &types.ChatTurnCompleteAction{TurnId: "turn"}}); err == nil {
		t.Fatal("the invalid time was accepted")
	}
}

func TestMovedSteeringDoesNotRepeatTheAnswer(t *testing.T) {
	steering := types.ResponsePart{Value: &types.SystemNotificationResponsePart{Content: types.StringOrMarkdown{Plain: new("go on")}, Meta: map[string]json.RawMessage{"wingman.steering": json.RawMessage(`{"id":"s"}`)}}}
	first := types.ResponsePart{Value: &types.MarkdownResponsePart{Id: "a", Content: "First "}}
	second := types.ResponsePart{Value: &types.MarkdownResponsePart{Id: "b", Content: "second"}}
	s := newSession("id", "ahp-session:/id")
	view := &turnView{turn: "turn"}
	text := ""
	for _, parts := range [][]types.ResponsePart{{steering}, {steering, first}, {first, steering}, {first, steering, second}} {
		s.chat.ActiveTurn = &types.ActiveTurn{Id: "turn", ResponseParts: parts}
		update := view.next(s)
		if update.reset {
			t.Fatal("took the answer back")
		}
		for _, message := range update.messages {
			for _, content := range message.Content {
				text += content.Text
			}
		}
	}
	if text != "First second" {
		t.Fatalf("%q", text)
	}
}
