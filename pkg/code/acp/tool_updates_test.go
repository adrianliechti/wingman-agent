package acp

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"image"
	"image/png"
	"testing"

	"github.com/adrianliechti/wingman-agent/pkg/acp"
	"github.com/adrianliechti/wingman-agent/pkg/harness"
)

func TestToolCompletionRetainsLatestOutput(t *testing.T) {
	for _, tc := range []struct {
		name    string
		start   []acp.ToolCallStartOpt
		updates [][]acp.ToolCallUpdateOpt
		want    string
	}{
		{name: "start text", start: []acp.ToolCallStartOpt{acp.WithStartContent([]acp.ToolCallContent{acp.ToolContent(acp.TextBlock("start output"))})}, want: "start output"},
		{name: "progress text", updates: [][]acp.ToolCallUpdateOpt{{acp.WithUpdateContent([]acp.ToolCallContent{acp.ToolContent(acp.TextBlock("progress output"))})}}, want: "progress output"},
		{name: "progress raw output", updates: [][]acp.ToolCallUpdateOpt{{acp.WithUpdateRawOutput("raw output")}}, want: "raw output"},
		{name: "empty text with raw output", updates: [][]acp.ToolCallUpdateOpt{{acp.WithUpdateContent([]acp.ToolCallContent{acp.ToolContent(acp.TextBlock(""))}), acp.WithUpdateRawOutput("raw output")}}, want: "raw output"},
		{name: "replacement text", updates: [][]acp.ToolCallUpdateOpt{
			{acp.WithUpdateContent([]acp.ToolCallContent{acp.ToolContent(acp.TextBlock("old output"))})},
			{acp.WithUpdateContent([]acp.ToolCallContent{acp.ToolContent(acp.TextBlock("replacement output"))})},
		}, want: "replacement output"},
		{name: "explicit clear", start: []acp.ToolCallStartOpt{acp.WithStartContent([]acp.ToolCallContent{acp.ToolDiffContent("file.txt", "new", "old")})}, updates: [][]acp.ToolCallUpdateOpt{{acp.WithUpdateContent([]acp.ToolCallContent{})}}},
		{name: "null clear", start: []acp.ToolCallStartOpt{acp.WithStartContent([]acp.ToolCallContent{acp.ToolContent(acp.TextBlock("start output"))}), acp.WithStartRawOutput("raw output")}, updates: [][]acp.ToolCallUpdateOpt{{
			func(u *acp.ToolCallUpdate) { u.Content = acp.PatchNull[[]acp.ToolCallContent]() },
			func(u *acp.ToolCallUpdate) { u.RawOutput = acp.PatchNull[json.RawMessage]() },
		}}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newTurnFixture(t)
			const id acp.ToolCallId = "call"
			f.apply(acp.StartToolCall(id, "tool", tc.start...))
			for _, opts := range tc.updates {
				f.apply(acp.UpdateToolCall(id, opts...))
			}
			result := toolResult(f.apply(acp.UpdateToolCall(id, acp.WithUpdateStatus(acp.ToolCallStatusCompleted))))
			if result == nil {
				t.Fatal("missing tool result")
			}
			if got := result.Content.Text(); got != tc.want {
				t.Fatalf("result = %q, want %q", got, tc.want)
			}
		})
	}
}

func TestToolCompletionPreservesOrderedImages(t *testing.T) {
	var pngBytes bytes.Buffer
	if err := png.Encode(&pngBytes, image.NewNRGBA(image.Rect(0, 0, 2, 2))); err != nil {
		t.Fatal(err)
	}
	content := []acp.ToolCallContent{
		acp.ToolContent(acp.TextBlock("before")),
		acp.ToolContent(acp.ImageBlock(base64.StdEncoding.EncodeToString(pngBytes.Bytes()), "image/png")),
		acp.ToolContent(acp.TextBlock("after")),
	}
	for _, status := range []acp.ToolCallStatus{acp.ToolCallStatusCompleted, acp.ToolCallStatusFailed} {
		for _, terminalStart := range []bool{false, true} {
			t.Run(string(status)+map[bool]string{false: "/update", true: "/start"}[terminalStart], func(t *testing.T) {
				f := newTurnFixture(t)
				const id acp.ToolCallId = "image-call"
				update := acp.StartToolCall(id, "read", acp.WithStartContent(content), acp.WithStartStatus(status))
				if !terminalStart {
					f.apply(acp.StartToolCall(id, "read"))
					f.apply(acp.UpdateToolCall(id, acp.WithUpdateContent(content)))
					update = acp.UpdateToolCall(id, acp.WithUpdateStatus(status))
				}
				// A call that is first seen ended shows as a call and its result.
				streamed := f.apply(update)
				if want := map[bool]int{false: 1, true: 2}[terminalStart]; len(streamed) != want {
					t.Fatalf("streamed %d messages, want %d: %+v", len(streamed), want, streamed)
				}
				result := toolResult(streamed)
				if result == nil {
					t.Fatalf("missing result: %+v", streamed)
				}
				blocks := result.Content
				if len(blocks) != 3 || blocks[0].Text == nil || *blocks[0].Text != "before" || blocks[1].Image == nil || blocks[2].Text == nil || *blocks[2].Text != "after" {
					t.Fatalf("lost block order: %+v", blocks)
				}
				if !bytes.Equal(blocks[1].Image.Data, pngBytes.Bytes()) || blocks[1].Image.MIMEType != "image/png" || result.IsError != (status == acp.ToolCallStatusFailed) {
					t.Fatalf("lost image or status: %+v", result)
				}
			})
		}
	}
}

// toolResult returns the tool result that ends what the turn streamed.
func toolResult(streamed []harness.Message) *harness.ToolResult {
	if len(streamed) == 0 {
		return nil
	}
	last := streamed[len(streamed)-1]
	if len(last.Content) != 1 {
		return nil
	}
	return last.Content[0].ToolResult
}
