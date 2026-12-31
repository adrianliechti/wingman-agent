package code

import (
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/adrianliechti/go-cli/termtext"
	"github.com/adrianliechti/go-cli/tui"
	"github.com/adrianliechti/wingman-agent/pkg/harness"
)

func TestCollapsedPastesPreservePayloadThroughEditsAndExpansion(t *testing.T) {
	e := NewEditor()
	first, second := strings.Repeat("日本語\n", 10), strings.Repeat("🦋", 1000)
	e.Insert("before ")
	e.InsertPaste(first)
	e.Insert(" between ")
	e.InsertPaste(second)
	e.Insert(" after [Paste 1 · 40 chars]")
	want := "before " + first + " between " + second + " after [Paste 1 · 40 chars]"
	if e.Text() != want || len(e.pastes) != 2 || len(e.value) > 150 {
		t.Fatal("paste did not collapse or altered its payload")
	}
	e.ReplaceRange(0, len("before"), "prefix")
	want = strings.Replace(want, "before", "prefix", 1)
	if e.Text() != want {
		t.Fatal("editing before a paste lost its payload")
	}
	lines, _ := e.Render(18, 20, EditorChrome{})
	for _, line := range lines {
		if termtext.Width(line) > 18 {
			t.Fatalf("narrow paste row overflowed: %q", line)
		}
	}
	if strings.Contains(strings.Join(lines, ""), first) {
		t.Fatal("render exposed the collapsed payload")
	}
	e.cursor = len(e.value)
	if !e.HandleKey(tui.KeyEvent{Key: tui.KeyRune, Rune: 'e', Alt: true}) || e.Text() != want || len(e.pastes) != 0 || e.cursor != utf8.RuneCountInString(want) {
		t.Fatal("Alt+E lost text or the logical cursor")
	}
	e.AddHistory(e.Text())
	e.SetText("")
	e.HistoryPrev()
	if e.Text() != want {
		t.Fatal("history lost the paste")
	}
}

func TestCollapsedPasteIsAnAtomicEditingUnit(t *testing.T) {
	for _, key := range []tui.Key{tui.KeyBackspace, tui.KeyDelete} {
		e := NewEditor()
		e.Insert("left ")
		e.InsertPaste(strings.Repeat("x", 1000))
		e.Insert(" right")
		paste := e.pastes[0]
		e.cursor = paste.start
		if key == tui.KeyBackspace {
			e.cursor = paste.end
		}
		e.HandleKey(tui.KeyEvent{Key: key})
		if e.Text() != "left  right" || len(e.pastes) != 0 {
			t.Fatalf("key %v partially deleted a paste: %q", key, e.Text())
		}
	}
	e := NewEditor()
	e.InsertPaste(strings.Repeat("x", 1000))
	e.HandleKey(tui.KeyEvent{Key: tui.KeyLeft})
	if e.cursor != 0 {
		t.Fatal("Left landed inside a placeholder")
	}
	e.HandleKey(tui.KeyEvent{Key: tui.KeyRight})
	if e.cursor != len(e.value) {
		t.Fatal("Right landed inside a placeholder")
	}
	e.ReplaceRange(2, 4, "replacement")
	if e.Text() != "replacement" || len(e.pastes) != 0 {
		t.Fatal("partial replacement left an orphaned payload")
	}
}

func TestModifiedEnterInsertsNewlineWithoutSubmitting(t *testing.T) {
	for _, key := range []tui.KeyEvent{{Key: tui.KeyEnter, Shift: true}, {Key: tui.KeyEnter, Alt: true}, {Key: tui.KeyCtrl, Rune: 'j'}} {
		e := NewEditor()
		e.Insert("first")
		if !e.HandleKey(key) {
			t.Fatalf("newline key was not consumed: %+v", key)
		}
		e.Insert("second")
		if e.Text() != "first\nsecond" || e.HandleKey(tui.KeyEvent{Key: tui.KeyEnter}) {
			t.Fatalf("newline/submission behavior changed for %+v", key)
		}
	}
}

func imageData(e *Editor) string {
	var data []string
	for _, image := range e.Images() {
		data = append(data, image.File.Data)
	}
	return strings.Join(data, ",")
}

func TestImagesArePartOfTheText(t *testing.T) {
	want := func(e *Editor, text, images string) {
		t.Helper()
		if e.Text() != text || imageData(e) != images {
			t.Fatalf("text %q with images %q, want %q with %q", e.Text(), imageData(e), text, images)
		}
	}
	e := NewEditor()
	e.Insert("is")
	e.InsertImage(&harness.File{Data: "a"})
	e.Insert("like")
	e.InsertImage(&harness.File{Data: "b", Name: "docs/b.png"})
	want(e, "is [Image 1] like [Image 2 · docs/b.png] ", "a,b")
	if shown := string(e.value); shown != "is [Image 1] like [Image 2 · b.png] " {
		t.Fatalf("shows %q", shown)
	}

	// Numbers follow the text, for the cursor as well.
	e.cursor = 0
	e.InsertImage(&harness.File{Data: "c"})
	e.Insert("x")
	want(e, "[Image 1] xis [Image 2] like [Image 3 · docs/b.png] ", "c,a,b")

	e.HandleKey(tui.KeyEvent{Key: tui.KeyBackspace})
	e.HandleKey(tui.KeyEvent{Key: tui.KeyBackspace})
	e.HandleKey(tui.KeyEvent{Key: tui.KeyBackspace})
	want(e, "is [Image 1] like [Image 2 · docs/b.png] ", "a,b")
	e.RemoveImage(0)
	want(e, "is  like [Image 1 · docs/b.png] ", "b")

	// Going through the history and expanding a paste keep them.
	e.cursor = len(e.value)
	e.InsertPaste(strings.Repeat("x", 1000))
	long := "is  like [Image 1 · docs/b.png] " + strings.Repeat("x", 1000)
	e.AddHistory("earlier")
	e.HistoryPrev()
	want(e, "earlier", "")
	e.HistoryNext()
	want(e, long, "b")
	if e.cursor = 3; !e.expandPastes() || e.cursor != 3 || e.expandPastes() {
		t.Fatalf("expanding moved the cursor to %d", e.cursor)
	}
	want(e, long, "b")
	e.Remember()
	e.SetText("")
	want(e, "", "")
	e.HistoryPrev()
	want(e, long, "b")
}

func TestImageNumbersCanGetLonger(t *testing.T) {
	e := NewEditor()
	for range 9 {
		e.InsertImage(&harness.File{Data: "x"})
	}
	e.Insert("end")
	e.cursor = 0
	e.InsertImage(&harness.File{Data: "first"})
	text := e.Text()
	if !strings.HasSuffix(text, "[Image 9] [Image 10] end") || len(e.Images()) != 10 {
		t.Fatalf("text = %q", text)
	}
	for _, paste := range e.pastes {
		if label := string(e.value[paste.start:paste.end]); label != paste.text {
			t.Fatalf("range covers %q, not %q", label, paste.text)
		}
	}
}

func TestDraftsGetTheirImagesBack(t *testing.T) {
	images := []harness.Content{{File: &harness.File{Data: "a"}}, {File: &harness.File{Data: "b", Name: "docs/b.png"}}}
	for text, want := range map[string]string{
		"日本 [Image 1] and [Image 2 · docs/b.png]": "日本 [Image 1] and [Image 2 · docs/b.png]",
		"from another client":                     "from another client [Image 1] [Image 2 · docs/b.png] ",
		"":                                        "[Image 1] [Image 2 · docs/b.png] ",
		"only [Image 2 · docs/b.png]":             "only [Image 1 · docs/b.png] [Image 2] ",
	} {
		e := NewEditor()
		e.SetText(text)
		e.AttachImages(images)
		if e.Text() != want || len(e.Images()) != 2 {
			t.Errorf("%q became %q with %d images, want %q", text, e.Text(), len(e.Images()), want)
		}
	}
}
