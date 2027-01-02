package truncation

import (
	"context"
	"fmt"
	"io"
	"strings"

	"github.com/adrianliechti/wingman-agent/pkg/harness/hook"
	"github.com/adrianliechti/wingman-agent/pkg/harness/tool"
	"github.com/adrianliechti/wingman-agent/pkg/text"
	"github.com/adrianliechti/wingman-agent/pkg/vfs"
)

const MaxBytes = tool.MaxInlineResultBytes

const headPreviewBytes = 4 * 1024

const tailPreviewBytes = 8 * 1024

// Scratch keeps oversized results on the filesystem the read tool uses.
// The zero value produces previews without writing files.
type Scratch struct {
	System vfs.System
	Dir    string
}

// New provides a post-tool adapter. Install Transform in Hooks.TransformToolResult
// when persistence must include context added by lifecycle hooks.
func New(scratchDir string) hook.PostToolUse {
	return Scratch{System: vfs.Host, Dir: scratchDir}.postToolUse()
}

func (s Scratch) postToolUse() hook.PostToolUse {
	return func(_ context.Context, call tool.ToolCall, result string) (hook.Outcome, error) {
		if len(result) <= MaxBytes {
			return hook.Outcome{}, nil
		}
		path := s.Write(call.Name, result)
		updated := formatPersisted(result, path)
		return hook.Outcome{UpdatedResult: &updated}, nil
	}
}

// Transform persists the assembled result after lifecycle hooks add context.
func Transform(scratchDir string) hook.TransformToolResult {
	return Scratch{System: vfs.Host, Dir: scratchDir}.Transform()
}

func (s Scratch) Transform() hook.TransformToolResult {
	truncate := s.postToolUse()
	return func(ctx context.Context, call tool.ToolCall, result string) (string, error) {
		outcome, err := truncate(ctx, call, result)
		if outcome.UpdatedResult != nil {
			return *outcome.UpdatedResult, err
		}
		return result, err
	}
}

// WriteScratch saves content under scratchDir and returns its path, or "" on failure.
func WriteScratch(scratchDir, toolName, content string) string {
	return Scratch{System: vfs.Host, Dir: scratchDir}.Write(toolName, content)
}

func (s Scratch) Write(toolName, content string) string {
	if s.Dir == "" || s.System == nil {
		return ""
	}
	if err := vfs.MkdirAll(s.System, s.Dir, 0o700); err != nil {
		return ""
	}

	f, err := vfs.CreateTemp(s.System, s.Dir, "result-"+sanitizeName(toolName)+"-*.txt")
	if err != nil {
		return ""
	}
	name := f.Name()
	if _, err := io.WriteString(f, content); err != nil {
		_ = f.Close()
		_ = s.System.Remove(name)
		return ""
	}
	if err := f.Close(); err != nil {
		_ = s.System.Remove(name)
		return ""
	}
	return name
}

func formatPersisted(result, scratchPath string) string {
	head := text.HeadLines(result, headPreviewBytes)
	tail := text.TailLines(result[len(head):], tailPreviewBytes)
	omitted := len(result) - len(head) - len(tail)

	var b strings.Builder
	b.WriteString("<persisted-output>\n")
	fmt.Fprintf(&b, "Output was %d bytes (%d lines); %d bytes omitted from this preview.", len(result), text.LineCount(result), omitted)
	if scratchPath != "" {
		fmt.Fprintf(&b, " Full output saved to: %s", scratchPath)
	}
	fmt.Fprintf(&b, "\n\nPreview (first %d bytes):\n\n%s", len(head), head)
	fmt.Fprintf(&b, "\n\n[... %d bytes omitted ...]\n\nPreview (last %d bytes):\n\n%s", omitted, len(tail), tail)
	if scratchPath != "" {
		b.WriteString("\n\nUse `read` on the path above to retrieve specific ranges.")
	}
	b.WriteString("\n</persisted-output>")
	return b.String()
}

func sanitizeName(s string) string {
	out := make([]byte, 0, len(s))
	for i := 0; i < len(s); i++ {
		c := s[i]
		switch {
		case c >= 'a' && c <= 'z', c >= 'A' && c <= 'Z', c >= '0' && c <= '9', c == '-', c == '_':
			out = append(out, c)
		default:
			out = append(out, '_')
		}
	}
	if len(out) == 0 {
		return "tool"
	}
	return string(out)
}
