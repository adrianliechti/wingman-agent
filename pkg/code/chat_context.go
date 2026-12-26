package code

import (
	"context"
	"fmt"
	"strings"

	"github.com/adrianliechti/wingman-agent/pkg/text"
)

const (
	// maxAttachedChat leaves most of the context window to the task itself.
	maxAttachedChat = 160 << 10
	maxAttachedText = 24 << 10
)

// ChatRef names another chat whose conversation goes along with an input.
type ChatRef struct {
	ID    string `json:"id"`
	Title string `json:"title,omitempty"`
}

// ChatTurn is one exchange of a chat in the words of its participants, without
// tool calls and hidden context.
type ChatTurn struct {
	User      string
	Assistant string
}

// ChatReader reads the chats an agent keeps, whether they are open or not.
type ChatReader interface {
	ChatTurns(ctx context.Context, sessionID string) ([]ChatTurn, error)
}

// AttachedChat is a chat as the model of another chat reads it. A long chat
// keeps its latest turns, which hold its results.
func AttachedChat(label, resource string, turns []ChatTurn) string {
	rendered := make([]string, len(turns))
	first, size := len(turns), 0
	for first > 0 {
		turn := turns[first-1]
		text := fmt.Sprintf("User:\n%s\n\nAssistant:\n%s\n", chatText(turn.User), chatText(turn.Assistant))
		if size += len(text); size > maxAttachedChat && first < len(turns) {
			break
		}
		first--
		rendered[first] = text
	}
	var b strings.Builder
	fmt.Fprintf(&b, "<attached_chat label=%q resource=%q>\n", label, resource)
	if first > 0 {
		fmt.Fprintf(&b, "[%d earlier turns of this chat left out]\n\n", first)
	}
	for _, text := range rendered[first:] {
		b.WriteString(text)
	}
	b.WriteString("</attached_chat>")
	return b.String()
}

// chatText keeps a text from ending the element that holds it.
func chatText(s string) string {
	return strings.ReplaceAll(text.TruncateHead(s, maxAttachedText), "</attached_chat", "<attached_chat")
}
