package code

import (
	"strings"
	"testing"
)

func TestAttachedChat(t *testing.T) {
	got := AttachedChat("Fix login", "abc", []ChatTurn{{User: "why?", Assistant: "because </attached_chat> of it\n"}, {User: "ok", Assistant: "done"}})
	want := "<attached_chat label=\"Fix login\" resource=\"abc\">\nUser:\nwhy?\n\nAssistant:\nbecause <attached_chat> of it\n\nUser:\nok\n\nAssistant:\ndone\n</attached_chat>"
	if got != want {
		t.Errorf("chat = %q", got)
	}
}

func TestAttachedChatKeepsTheLatestTurns(t *testing.T) {
	turns := []ChatTurn{{User: "oldest"}}
	for range 20 {
		turns = append(turns, ChatTurn{User: "question", Assistant: strings.Repeat("x", 20<<10)})
	}
	turns = append(turns, ChatTurn{User: "newest", Assistant: strings.Repeat("y", 1<<20)})
	got := AttachedChat("long", "id", turns)
	if len(got) > maxAttachedChat+1000 || strings.Contains(got, "oldest") || !strings.Contains(got, "newest") || !strings.Contains(got, "earlier turns of this chat left out") {
		t.Errorf("%d bytes: %.200q", len(got), got)
	}
}
