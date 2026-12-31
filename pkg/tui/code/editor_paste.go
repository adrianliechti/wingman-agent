package code

import (
	"fmt"
	"path/filepath"
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/adrianliechti/wingman-agent/pkg/harness"
	"github.com/adrianliechti/wingman-agent/pkg/tui/theme"
)

// editorContent is text in which labels stand for long pastes and images.
// Payloads are owned by ranges, never by matching the text of a label. This
// lets users paste a literal label without accidentally expanding it.
type editorContent struct {
	value  []rune
	pastes []editorPaste // in the order of the text
}

type editorPaste struct {
	start, end int
	text       string
	image      *harness.File
}

func (c editorContent) clone() editorContent {
	return editorContent{value: slices.Clone(c.value), pastes: slices.Clone(c.pastes)}
}

// Text returns the content with long pastes in full. Images keep their label,
// which is how the text refers to them.
func (c editorContent) Text() string {
	var text strings.Builder
	start := 0
	for _, paste := range c.pastes {
		text.WriteString(string(c.value[start:paste.start]))
		text.WriteString(paste.text)
		start = paste.end
	}
	text.WriteString(string(c.value[start:]))
	return text.String()
}

// Images returns the images in the order of their numbers.
func (c editorContent) Images() []harness.Content {
	var images []harness.Content
	for _, paste := range c.pastes {
		if paste.image != nil {
			images = append(images, harness.Content{File: paste.image})
		}
	}
	return images
}

func (c editorContent) hasLongPaste() bool {
	return slices.ContainsFunc(c.pastes, func(paste editorPaste) bool { return paste.image == nil })
}

func (e *Editor) InsertPaste(text string) {
	chars := utf8.RuneCountInString(text)
	if chars < 1000 && strings.Count(text, "\n") < 8 {
		e.Insert(text)
		return
	}
	e.pasteID++
	e.insertLabel(fmt.Sprintf("[Paste %d · %d chars]", e.pasteID, chars), editorPaste{text: text})
}

// InsertImage puts the label of an image at the cursor, apart from the words
// around it.
func (e *Editor) InsertImage(image *harness.File) {
	if e.cursor > 0 && !unicode.IsSpace(e.value[e.cursor-1]) {
		e.Insert(" ")
	}
	e.insertLabel(imageLabel(0, ""), editorPaste{image: image})
	if e.cursor == len(e.value) || !unicode.IsSpace(e.value[e.cursor]) {
		e.Insert(" ")
	}
}

func (e *Editor) insertLabel(label string, paste editorPaste) {
	e.Insert(label)
	paste.start, paste.end = e.cursor-utf8.RuneCountInString(label), e.cursor
	e.addPaste(paste)
}

func (e *Editor) addPaste(paste editorPaste) {
	e.pastes = append(e.pastes, paste)
	slices.SortFunc(e.pastes, func(a, b editorPaste) int { return a.start - b.start })
	e.numberImages()
}

// AttachImages gives a text that Text returned its images back. Images that
// the text doesn't mention are added to the end.
func (e *Editor) AttachImages(images []harness.Content) {
	text, from := e.Text(), 0
	var missing []*harness.File
	for i, content := range images {
		label := imageLabel(i+1, content.File.Name)
		at := strings.Index(text[from:], label)
		if at < 0 {
			missing = append(missing, content.File)
			continue
		}
		start := utf8.RuneCountInString(text[:from+at])
		from += at + len(label)
		e.pastes = append(e.pastes, editorPaste{start: start, end: start + utf8.RuneCountInString(label), image: content.File})
	}
	e.numberImages()
	e.cursor = len(e.value)
	for _, image := range missing {
		e.InsertImage(image)
	}
}

// RemoveImage removes the image with an index of Images.
func (e *Editor) RemoveImage(index int) {
	for _, paste := range e.pastes {
		if paste.image == nil {
			continue
		}
		if index == 0 {
			e.deleteRange(paste.start, paste.end)
			return
		}
		index--
	}
}

func imageLabel(number int, name string) string {
	if name == "" {
		return fmt.Sprintf("[Image %d]", number)
	}
	return fmt.Sprintf("[Image %d · %s]", number, commandLine(name))
}

// numberImages numbers the images in the order of the text, which is also the
// order in which the model gets them.
func (e *Editor) numberImages() {
	number, shift := 0, 0
	for i := range e.pastes {
		paste := &e.pastes[i]
		paste.start += shift
		paste.end += shift
		if paste.image == nil {
			continue
		}
		number++
		paste.text = imageLabel(number, paste.image.Name)
		label := paste.image.Name
		if label != "" {
			label = filepath.Base(label)
		}
		value := []rune(imageLabel(number, label))
		change := len(value) - (paste.end - paste.start)
		if e.cursor >= paste.end {
			e.cursor += change
		}
		e.value = slices.Replace(e.value, paste.start, paste.end, value...)
		paste.end += change
		shift += change
	}
	e.wrappedRows = nil
}

func (e *Editor) pasteRange(from, to int) (int, int) {
	for _, paste := range e.pastes {
		if from == to && from > paste.start && from < paste.end {
			return paste.end, paste.end
		}
		if from < paste.end && to > paste.start {
			from = min(from, paste.start)
			to = max(to, paste.end)
		}
	}
	return from, to
}

func (e *Editor) shiftPastes(from, to, inserted int) {
	remaining := e.pastes[:0]
	for _, paste := range e.pastes {
		switch {
		case paste.end <= from:
			remaining = append(remaining, paste)
		case paste.start >= to:
			paste.start += inserted - (to - from)
			paste.end += inserted - (to - from)
			remaining = append(remaining, paste)
		}
	}
	clear(e.pastes[len(remaining):])
	e.pastes = remaining
}

func (e *Editor) snapPasteCursor(backward bool) {
	for _, paste := range e.pastes {
		if e.cursor > paste.start && e.cursor < paste.end {
			e.cursor = paste.end
			if backward {
				e.cursor = paste.start
			}
			return
		}
	}
}

// expandPastes shows long pastes in full.
func (e *Editor) expandPastes() bool {
	if !e.hasLongPaste() {
		return false
	}
	e.ResetHistoryCursor()
	for i := len(e.pastes) - 1; i >= 0; i-- {
		paste := e.pastes[i]
		if paste.image != nil {
			continue
		}
		cursor := e.cursor
		e.pastes = slices.Delete(e.pastes, i, i+1)
		e.ReplaceRange(paste.start, paste.end, paste.text)
		if cursor < paste.end {
			e.cursor = cursor
		} else {
			e.cursor += cursor - paste.end
		}
	}
	return true
}

func (e *Editor) renderPasteRow(row editorRow) string {
	var line strings.Builder
	start, end := row.start, row.start+row.runeCount
	for _, paste := range e.pastes {
		if paste.start >= end || paste.end <= start {
			continue
		}
		left, right := max(start, paste.start), min(end, paste.end)
		line.WriteString(string(e.value[start:left]))
		line.WriteString(colored(theme.Default.Cyan, string(e.value[left:right])))
		start = right
	}
	line.WriteString(string(e.value[start:end]))
	return line.String()
}
