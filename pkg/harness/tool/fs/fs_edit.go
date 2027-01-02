package fs

import (
	"fmt"
	"strings"
	"unicode/utf8"

	"github.com/adrianliechti/wingman-agent/pkg/harness/tool"
	"github.com/adrianliechti/wingman-agent/pkg/vfs"
)

func EditTool(root *vfs.Root, allowedWriteRoots ...string) tool.Tool {
	return batchEditTool(root, nil, allowedWriteRoots...)
}

type editOp struct {
	oldText    string
	newText    string
	replaceAll bool
	hasEdit    bool
	deleteFile bool
	moveTo     string
}

func newEditOp(entry map[string]any) (editOp, error) {
	// Models routinely fill optional fields with null, false, or "". Those all
	// mean "not set"; only a meaningful value selects a delete or a move.
	field := func(key string) (any, bool) {
		value, exists := entry[key]
		return value, exists && value != nil
	}
	blank := func(value any, present bool) bool {
		text, isText := value.(string)
		return !present || (isText && text == "")
	}

	deleteFile := false
	if value, exists := field("delete"); exists {
		var ok bool
		deleteFile, ok = value.(bool)
		if !ok {
			return editOp{}, fmt.Errorf("delete must be a boolean")
		}
	}

	moveTo := ""
	if value, exists := field("move_to"); exists {
		text, ok := value.(string)
		if !ok {
			return editOp{}, fmt.Errorf("move_to must be a string")
		}
		moveTo = strings.TrimSpace(text)
	}

	oldVal, hasOld := field("old_string")
	newVal, hasNew := field("new_string")

	replaceAll := false
	if value, exists := field("replace_all"); exists {
		var ok bool
		replaceAll, ok = value.(bool)
		if !ok {
			return editOp{}, fmt.Errorf("replace_all must be a boolean")
		}
	}

	if deleteFile {
		if moveTo != "" {
			return editOp{}, fmt.Errorf("delete cannot be combined with move_to")
		}
		if replaceAll {
			return editOp{}, fmt.Errorf("delete cannot be combined with replace_all")
		}
		if !blank(oldVal, hasOld) {
			return editOp{}, fmt.Errorf("delete cannot be combined with old_string")
		}
		if !blank(newVal, hasNew) {
			return editOp{}, fmt.Errorf("delete cannot be combined with new_string")
		}
		return editOp{deleteFile: true}, nil
	}

	// A move without replacement text relocates the file unchanged, whether the
	// text fields were omitted or sent empty.
	if moveTo != "" && blank(oldVal, hasOld) && blank(newVal, hasNew) {
		if replaceAll {
			return editOp{}, fmt.Errorf("replace_all requires old_string and new_string")
		}
		return editOp{moveTo: moveTo}, nil
	}

	oldText, ok := oldVal.(string)
	if !ok {
		return editOp{}, fmt.Errorf("old_string is required")
	}

	newText, ok := newVal.(string)
	if !ok {
		return editOp{}, fmt.Errorf("new_string is required")
	}
	if !utf8.ValidString(oldText) || !utf8.ValidString(newText) || strings.ContainsRune(oldText, 0) || strings.ContainsRune(newText, 0) {
		return editOp{}, fmt.Errorf("old_string and new_string must be UTF-8 text without NUL bytes")
	}

	if oldText == newText && oldText != "" {
		return editOp{}, fmt.Errorf("old_string and new_string are identical")
	}

	return editOp{
		oldText:    normalizeToLF(oldText),
		newText:    normalizeToLF(newText),
		replaceAll: replaceAll,
		hasEdit:    true,
		moveTo:     moveTo,
	}, nil
}

func applyEditOp(content string, op editOp, pathArg string) (string, error) {
	if err := checkEditSize(pathArg, int64(len(op.newText))); err != nil {
		return "", err
	}
	if op.oldText == "" {
		if content != "" {
			if op.newText == "" {
				return "", fmt.Errorf("%s has content, so an empty old_string and new_string change nothing; to delete the file use the `delete` tool", pathArg)
			}
			return "", fmt.Errorf("cannot create or replace empty file %s: file already has content", pathArg)
		}
		return op.newText, nil
	}

	newContent, found, err := applyMatchedEdit(content, op, pathArg)
	if found || err != nil {
		return newContent, err
	}

	// The model often copies from `read` output: the line-number gutter or a
	// uniformly shifted indentation would otherwise cost a retry turn.
	if oldText, newText, ok := stripReadLineNumbers(op.oldText, op.newText); ok {
		op.oldText, op.newText = oldText, newText
		newContent, found, err = applyMatchedEdit(content, op, pathArg)
		if found || err != nil {
			return newContent, err
		}
	}

	newContent, found, err = applyIndentShiftedEdit(content, op, pathArg)
	if found || err != nil {
		return newContent, err
	}

	newContent, found, err = applyBlankLineTolerantEdit(content, op, pathArg)
	if found || err != nil {
		return newContent, err
	}

	return "", missingOldStringError(content, op.oldText, pathArg)
}

// Use one matching rule for discovery, ambiguity checks and replacement.
// An exact match takes precedence over any typographic alternatives.
func applyMatchedEdit(content string, op editOp, pathArg string) (string, bool, error) {
	match, first := findEditMatches(content, op.oldText)
	if first < 0 {
		return "", false, nil
	}
	var updated string
	switch {
	case !op.replaceAll:
		// Advance by one byte to include overlapping matches.
		if second := strings.Index(match.text[first+1:], match.needle); second >= 0 {
			return "", true, ambiguousEditError(content, pathArg, match, first, first+1+second)
		}
		start, end := match.originalSpan(content, first)
		replacement := preserveEditQuoteStyle(op.oldText, content[start:end], op.newText)
		if err := checkEditSize(pathArg, int64(len(content)-(end-start))+int64(len(replacement))); err != nil {
			return "", true, err
		}
		updated = content[:start] + replacement + content[end:]
	case match.rule == exactText:
		n := strings.Count(content, op.oldText)
		if err := checkEditSize(pathArg, int64(len(content))+int64(n)*int64(len(op.newText)-len(op.oldText))); err != nil {
			return "", true, err
		}
		updated = strings.ReplaceAll(content, op.oldText, op.newText)
	default:
		var err error
		updated, err = match.replaceAll(content, first, op, pathArg)
		if err != nil {
			return "", true, err
		}
	}
	if updated == content {
		if op.replaceAll {
			return "", true, fmt.Errorf("replace_all made no progress in %s. Use an exact old_string or a replacement that changes the matched text", pathArg)
		}
		return "", true, fmt.Errorf("no changes made to %s. The replacement produced identical content", pathArg)
	}
	return updated, true, nil
}

// Scan the original matches left to right without rescanning replacement text.
func (m editMatch) replaceAll(content string, first int, op editOp, path string) (string, error) {
	var b strings.Builder
	b.Grow(len(content))
	pos := 0
	for index := first; ; {
		start, end := m.originalSpan(content, index)
		// Adjacent fuzzy matches can share whitespace before a newline.
		start = max(pos, start)
		replacement := preserveEditQuoteStyle(op.oldText, content[start:end], op.newText)
		if err := checkEditSize(path, int64(b.Len()+start-pos)+int64(len(replacement))); err != nil {
			return "", err
		}
		b.WriteString(content[pos:start])
		b.WriteString(replacement)
		pos = end
		index += len(m.needle)
		next := strings.Index(m.text[index:], m.needle)
		if next < 0 {
			break
		}
		index += next
	}
	if err := checkEditSize(path, int64(b.Len()+len(content)-pos)); err != nil {
		return "", err
	}
	b.WriteString(content[pos:])
	return b.String(), nil
}

func ambiguousEditError(content, path string, match editMatch, first, second int) error {
	a, b := match.offset(first), match.offset(second)
	line := strings.Count(content[:a], "\n") + 1
	other := line + strings.Count(content[a:b], "\n")
	count := "2"
	if strings.Contains(match.text[second+1:], match.needle) {
		count = "more than 2"
	}
	return fmt.Errorf("found %s occurrences of the text in %s (first matches on lines %d and %d). Use a unique old_string with surrounding context, or set replace_all=true to change all occurrences", count, path, line, other)
}

func checkEditSize(path string, size int64) error {
	if size > MaxEditFileBytes {
		return fmt.Errorf("file %s would exceed %d bytes; edits are capped at %d bytes", path, MaxEditFileBytes, MaxEditFileBytes)
	}
	return nil
}

func preserveEditQuoteStyle(oldText, actualOldText, newText string) string {
	if oldText == actualOldText {
		return newText
	}

	result := newText
	if strings.ContainsAny(actualOldText, "“”") && !strings.ContainsAny(oldText, "“”") && !strings.Contains(actualOldText, "\"") {
		result = applyCurlyQuotes(result, '"', '“', '”')
	}
	if strings.ContainsAny(actualOldText, "‘’") && !strings.ContainsAny(oldText, "‘’") && !strings.Contains(actualOldText, "'") {
		result = applyCurlyQuotes(result, '\'', '‘', '’')
	}
	return result
}

// Only ASCII delimiters introduce an opening quote. Looking back one byte
// also handles apostrophes and text after a multibyte character.
func applyCurlyQuotes(text string, quote, open, close rune) string {
	n := strings.Count(text, string(quote))
	if n == 0 {
		return text
	}
	var b strings.Builder
	b.Grow(len(text) + 2*n)
	for i, r := range text {
		if r == quote {
			r = close
			if i == 0 || strings.IndexByte(" \t\n\r([{", text[i-1]) >= 0 {
				r = open
			}
		}
		b.WriteRune(r)
	}
	return b.String()
}
