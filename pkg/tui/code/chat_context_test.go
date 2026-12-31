package code

import (
	"context"
	"errors"
	"iter"
	"strings"
	"testing"
	"time"

	"github.com/adrianliechti/go-cli/termtext"
	"github.com/adrianliechti/wingman-agent/internal/testenv"
	"github.com/adrianliechti/wingman-agent/pkg/code"
	"github.com/adrianliechti/wingman-agent/pkg/harness"
)

type chatTestAgent struct {
	*uiTestAgent
	contexts chan []string
	inputs   chan string
	broken   bool
}

func (a *chatTestAgent) ChatTurns(_ context.Context, id string) ([]code.ChatTurn, error) {
	if a.broken {
		return nil, errors.New("damaged journal")
	}
	return []code.ChatTurn{{User: "question in " + id, Assistant: "the heron flies at dawn"}}, nil
}

func (a *chatTestAgent) Send(ctx context.Context, _ string, input []harness.Content) (iter.Seq2[harness.Message, error], error) {
	a.contexts <- harness.InputContextFromContext(ctx)
	a.inputs <- input[0].Text
	return func(func(harness.Message, error) bool) {}, nil
}

func runUntil(t *testing.T, a *App, done func() bool) {
	t.Helper()
	deadline := time.After(10 * time.Second)
	for !done() {
		select {
		case fn := <-a.queue:
			fn()
		case <-deadline:
			t.Fatal("the app did not get there")
		}
	}
}

func TestChatCommandAddsAnotherChatToTheNextMessage(t *testing.T) {
	testenv.WingmanHome(t)
	testenv.UserHome(t)
	a, base := newStreamTestApp(nil)
	base.sessions = []code.SessionInfo{{ID: "session", Title: "This one"}, {ID: "other", Title: "Birds"}}
	agent := &chatTestAgent{uiTestAgent: base, contexts: make(chan []string, 1), inputs: make(chan string, 1)}
	a.agent = agent
	a.editor = NewEditor()
	a.turns = code.NewTurnManager(a.ctx, agent, a.handleTurnEvent)
	defer a.turns.Close()

	cmd := a.findBuiltin("/chat")
	if cmd == nil {
		t.Fatal("/chat is missing")
	}
	add := func() {
		cmd.Run(a)
		runUntil(t, a, func() bool { return a.popup != nil })
		if len(a.popup.list.Items) != 1 || a.popup.list.Items[0].Label != "Birds" {
			t.Fatalf("items = %+v", a.popup.list.Items)
		}
		a.popup.onAccept([]string{"other"})
		a.popup = nil
	}
	add()
	add() // The same chat goes along once.
	if len(a.pendingChats) != 1 || !strings.Contains(termtext.Strip(strings.Join(a.attachmentLines(80), "")), "chat: Birds") {
		t.Fatalf("pending = %+v", a.pendingChats)
	}
	if draft := a.currentDraft(); len(draft.Chats) != 1 {
		t.Errorf("draft = %+v", draft)
	}

	a.editor.SetText("what flies?")
	agent.broken = true
	a.submitInput()
	if a.editor.Text() != "what flies?" || len(a.pendingChats) != 1 {
		t.Error("a chat that cannot be read must keep the draft")
	}
	agent.broken = false
	a.submitInput()
	select {
	case got := <-agent.contexts:
		if len(got) != 1 || !strings.HasPrefix(got[0], `<attached_chat label="Birds" resource="other">`) || !strings.Contains(got[0], "the heron flies at dawn") {
			t.Errorf("context = %q", got)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("nothing was sent")
	}
	if input := <-agent.inputs; input != "what flies?\n[chat: Birds]" {
		t.Errorf("input = %q", input)
	}
	if len(a.pendingChats) != 0 {
		t.Error("the chat stays attached")
	}
}

func TestChatCommandRequiresReadableChats(t *testing.T) {
	a, _ := newStreamTestApp(nil)
	if a.findBuiltin("/chat") != nil {
		t.Error("/chat offered for an agent whose chats cannot be read")
	}
}

func TestQueuedInputKeepsItsChats(t *testing.T) {
	a, _ := newStreamTestApp(nil)
	a.editor = NewEditor()
	a.editQueuedInput(code.TurnInput{ID: "q", Content: []harness.Content{{Text: "later"}}, Display: &code.TurnInputDisplay{Text: "later", Chats: []code.ChatRef{{ID: "other", Title: "Birds"}}}})
	if len(a.pendingChats) != 1 || a.pendingChats[0].ID != "other" {
		t.Errorf("pending = %+v", a.pendingChats)
	}
	a.endQueueEdit()
	if len(a.pendingChats) != 0 {
		t.Error("the chat leaked into the draft")
	}
}
