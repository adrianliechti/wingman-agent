package acp

import (
	"fmt"
	"strings"
	"time"

	"github.com/adrianliechti/wingman-agent/pkg/diff"
)

// FileReplacement is a change to a text file given as its old and new text.
// A nil OldText is a file that did not exist; Delete is a file that is gone.
type FileReplacement struct {
	Path    string
	OldText *string
	NewText string
	Delete  bool
	Meta    Meta
}

// Diff returns the change in its wire form. The patch is left out when the
// text did not change.
func (r FileReplacement) Diff() *ToolCallContentDiff {
	operation := DiffOperationModify
	newText := r.NewText
	switch {
	case r.Delete:
		operation = DiffOperationDelete
		newText = ""
	case r.OldText == nil:
		operation = DiffOperationAdd
	}
	var oldText string
	if r.OldText != nil {
		oldText = *r.OldText
	}
	fileType := DiffFileTypeText
	result := &ToolCallContentDiff{
		Changes: []DiffChange{{Operation: operation, Path: r.Path, FileType: &fileType}},
		Meta:    r.Meta,
	}
	if oldText != newText {
		result.Patch = &DiffPatch{Format: DiffPatchFormatGitPatch, Text: replacementPatch(r.Path, operation, oldText, newText)}
	}
	return result
}

const (
	// patchContext is the number of unchanged lines around a change, as in
	// git's default.
	patchContext = 3
	// patchTimeout bounds the search for a small diff. Past it the rest of
	// the text is reported as replaced, which is still a correct patch.
	patchTimeout = 200 * time.Millisecond
	// patchMaxLines is where line matching is skipped: the line differ can
	// tell only about a million distinct lines apart.
	patchMaxLines = 500_000
)

// lineChange replaces old lines [oldStart, oldEnd) with new lines
// [newStart, newEnd).
type lineChange struct {
	oldStart, oldEnd int
	newStart, newEnd int
}

// replacementPatch is a git patch that turns the old text into the new, with
// one hunk per group of nearby changed lines.
func replacementPatch(path string, operation DiffOperation, oldText, newText string) string {
	var patch strings.Builder
	quoted := gitPatchPath(path)
	oldPath, newPath := quoted, quoted
	fmt.Fprintf(&patch, "diff --git %s %s\n", quoted, quoted)
	// Git reads /dev/null as a missing side only after one of these lines.
	// The real mode is not known here; a regular file is the likely one.
	switch operation {
	case DiffOperationAdd:
		oldPath = "/dev/null"
		patch.WriteString("new file mode 100644\n")
	case DiffOperationDelete:
		newPath = "/dev/null"
		patch.WriteString("deleted file mode 100644\n")
	}
	fmt.Fprintf(&patch, "--- %s\n+++ %s\n", oldPath, newPath)

	oldLines, newLines := patchLines(oldText), patchLines(newText)
	changes := lineChanges(oldText, newText, oldLines, newLines)
	for first := 0; first < len(changes); {
		// Changes whose context would touch or overlap share a hunk.
		last := first
		for last+1 < len(changes) && changes[last+1].oldStart-changes[last].oldEnd <= 2*patchContext {
			last++
		}
		oldFrom := max(changes[first].oldStart-patchContext, 0)
		oldTo := min(changes[last].oldEnd+patchContext, len(oldLines))
		newFrom := changes[first].newStart - (changes[first].oldStart - oldFrom)
		newTo := changes[last].newEnd + (oldTo - changes[last].oldEnd)
		fmt.Fprintf(&patch, "@@ -%s +%s @@\n", hunkRange(oldFrom, oldTo), hunkRange(newFrom, newTo))
		cursor := oldFrom
		for _, change := range changes[first : last+1] {
			writePatchLines(&patch, " ", oldLines[cursor:change.oldStart])
			writePatchLines(&patch, "-", oldLines[change.oldStart:change.oldEnd])
			writePatchLines(&patch, "+", newLines[change.newStart:change.newEnd])
			cursor = change.oldEnd
		}
		writePatchLines(&patch, " ", oldLines[cursor:oldTo])
		first = last + 1
	}
	return patch.String()
}

// patchLines splits text into lines that keep their terminator, so that a
// last line without a newline differs from the same line with one.
func patchLines(text string) []string {
	if text == "" {
		return nil
	}
	lines := strings.SplitAfter(text, "\n")
	if lines[len(lines)-1] == "" {
		lines = lines[:len(lines)-1]
	}
	return lines
}

// lineChanges returns the changed line ranges in order. The texts differ.
func lineChanges(oldText, newText string, oldLines, newLines []string) []lineChange {
	whole := []lineChange{{oldEnd: len(oldLines), newEnd: len(newLines)}}
	if len(oldLines) == 0 || len(newLines) == 0 || len(oldLines)+len(newLines) > patchMaxLines {
		return whole
	}
	hunks := diff.LineHunks(oldText, newText, patchTimeout)
	changes := make([]lineChange, 0, len(hunks))
	oldIndex, newIndex := lineIndex(oldLines), lineIndex(newLines)
	for _, hunk := range hunks {
		change := lineChange{
			oldStart: oldIndex(hunk.BeforeStart), oldEnd: oldIndex(hunk.BeforeEnd),
			newStart: newIndex(hunk.AfterStart), newEnd: newIndex(hunk.AfterEnd),
		}
		// The hunks are ranges of whole lines in ascending order; anything
		// else would not be a patch of these texts.
		if change.oldStart < 0 || change.oldEnd < 0 || change.newStart < 0 || change.newEnd < 0 {
			return whole
		}
		changes = append(changes, change)
	}
	if len(changes) == 0 {
		return whole
	}
	return changes
}

// lineIndex maps ascending byte offsets of line starts to line numbers. It
// returns -1 for an offset inside a line or before an earlier one.
func lineIndex(lines []string) func(offset int) int {
	line, start := 0, 0
	return func(offset int) int {
		for start < offset && line < len(lines) {
			start += len(lines[line])
			line++
		}
		if start != offset {
			return -1
		}
		return line
	}
}

// hunkRange is the start and length of lines [from, to), counted from one.
// An empty range names the line before it, as git does.
func hunkRange(from, to int) string {
	if from == to {
		return fmt.Sprintf("%d,0", from)
	}
	return fmt.Sprintf("%d,%d", from+1, to-from)
}

func writePatchLines(patch *strings.Builder, prefix string, lines []string) {
	for _, line := range lines {
		patch.WriteString(prefix)
		patch.WriteString(line)
		if !strings.HasSuffix(line, "\n") {
			patch.WriteString("\n\\ No newline at end of file\n")
		}
	}
}

// Git quotes unusual bytes with three octal digits, including each UTF-8
// byte. Go string quoting would emit escapes Git cannot read.
func gitPatchPath(path string) string {
	if !strings.ContainsFunc(path, func(r rune) bool { return r <= ' ' || r >= 0x7f || r == '"' || r == '\\' }) {
		return path
	}
	var quoted strings.Builder
	quoted.WriteByte('"')
	for i := range len(path) {
		b := path[i]
		switch {
		case b == '"' || b == '\\':
			quoted.WriteByte('\\')
			quoted.WriteByte(b)
		case b < ' ' || b >= 0x7f:
			fmt.Fprintf(&quoted, "\\%03o", b)
		default:
			quoted.WriteByte(b)
		}
	}
	quoted.WriteByte('"')
	return quoted.String()
}
