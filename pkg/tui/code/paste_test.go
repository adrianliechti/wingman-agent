package code

import (
	"bytes"
	"errors"
	"fmt"
	"image"
	"image/png"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/adrianliechti/go-cli/clipboard"
	"github.com/adrianliechti/go-cli/tui"
	"github.com/adrianliechti/wingman-agent/pkg/code"
	"github.com/adrianliechti/wingman-agent/pkg/fileuri"
	"github.com/adrianliechti/wingman-agent/pkg/harness"
)

func TestNormalizePastedText(t *testing.T) {
	got := normalizePastedText("one\r\ntwo\rthree\x00\x07\tfour \x1b[31mred\x1b[0m")
	if want := "one\ntwo\nthree\tfour red"; got != want {
		t.Fatalf("normalizePastedText() = %q, want %q", got, want)
	}
}

func TestHandlePasteRoutesStandalonePopupQuery(t *testing.T) {
	a := &App{
		agent:  newUITestAgent(nil),
		editor: NewEditor(),
		popup:  newPopup(popupList, "Pick", []PopupItem{{ID: "1", Label: "hello world"}}, nil),
	}

	a.handlePaste("hello\r\n world\x00")

	if got := a.popup.list.Query; got != "hello world" {
		t.Fatalf("popup query = %q, want %q", got, "hello world")
	}
	if got := a.editor.Text(); got != "" {
		t.Fatalf("editor text = %q, want empty", got)
	}
}

func TestHandlePasteSeparatesExistingPopupQuery(t *testing.T) {
	popup := newPopup(popupList, "Pick", []PopupItem{{ID: "1", Label: "hello world"}}, nil)
	popup.SetQuery("hello")
	a := &App{agent: newUITestAgent(nil), editor: NewEditor(), popup: popup}

	a.handlePaste("world")

	if got := popup.list.Query; got != "hello world" {
		t.Fatalf("popup query = %q, want %q", got, "hello world")
	}
}

func TestHandlePasteRoutesFocusedOverlaySearch(t *testing.T) {
	overlay := newTwoPaneOverlay("Problems", "", 1, nil, nil, func(int) string { return "nee dle" })
	overlay.searching = true
	a := &App{agent: newUITestAgent(nil), editor: NewEditor(), overlay: overlay}

	a.handlePaste("nee\r\ndle")

	if got := overlay.list.Query; got != "nee dle" {
		t.Fatalf("overlay query = %q, want %q", got, "nee dle")
	}
	if overlay.list.Len() != 1 {
		t.Fatalf("%d matches, want one", overlay.list.Len())
	}
	if got := a.editor.Text(); got != "" {
		t.Fatalf("editor text = %q, want empty", got)
	}
}

func TestHandlePasteDoesNotLeakThroughOverlay(t *testing.T) {
	overlay := newTwoPaneOverlay("Problems", "", 0, nil, nil, nil)
	a := &App{agent: newUITestAgent(nil), editor: NewEditor(), overlay: overlay}

	a.handlePaste("hidden")

	if got := a.editor.Text(); got != "" {
		t.Fatalf("editor text = %q, want empty", got)
	}
}

func TestTranscriptSearchAcceptsPaste(t *testing.T) {
	overlay := &transcriptOverlay{
		searching: true,
		selected:  0,
		entries: []transcriptEntry{{
			kind: transcriptAssistant, raw: "hello world", selectable: true,
		}},
	}

	if !overlay.HandlePaste("hello\r\nworld") {
		t.Fatal("focused transcript search did not handle paste")
	}
	if got := overlay.query; got != "hello world" {
		t.Fatalf("query = %q, want %q", got, "hello world")
	}
	if len(overlay.matches) != 1 {
		t.Fatalf("matches = %v, want one match", overlay.matches)
	}
}

func TestAskPasteStaysText(t *testing.T) {
	a := &App{agent: newUITestAgent(nil), editor: NewEditor(), askActive: true}
	a.handlePaste("./answer.txt")
	if got := a.editor.Text(); got != "./answer.txt" {
		t.Fatalf("editor text = %q, want path as answer text", got)
	}
	if len(a.pendingFiles) != 0 {
		t.Fatalf("pending files = %v, want none", a.pendingFiles)
	}
}

func TestClipboardImageDoesNotAttachBehindPopup(t *testing.T) {
	a := &App{
		agent:  newUITestAgent(nil),
		editor: NewEditor(),
		popup:  newPopup(popupList, "Pick", nil, nil),
	}
	a.applyClipboard(clipboard.Content{}, "data:image/png;base64,aW1hZ2U=", nil)
	if a.editor.Text() != "" {
		t.Fatalf("editor text = %q, want none", a.editor.Text())
	}
}

func TestPasteFromClipboardUsesInjectedReader(t *testing.T) {
	a := &App{
		agent:  newUITestAgent(nil),
		editor: NewEditor(),
		queue:  make(chan func(), 1),
		quit:   make(chan struct{}),
		clipboardRead: func() (clipboard.Content, error) {
			return clipboard.Content{Text: "one\r\ntwo\x00"}, nil
		},
	}

	a.pasteFromClipboard(false)
	select {
	case fn := <-a.queue:
		fn()
	case <-time.After(time.Second):
		t.Fatal("clipboard callback was not posted")
	}

	if got := a.editor.Text(); got != "one\ntwo" {
		t.Fatalf("editor text = %q, want normalized paste", got)
	}
}

func TestClipboardShortcutUsesFocusedInput(t *testing.T) {
	for _, target := range []string{"composer", "picker", "overlay search"} {
		for _, alt := range []bool{false, true} {
			t.Run(fmt.Sprintf("%s/alt=%t", target, alt), func(t *testing.T) {
				a := &App{
					agent: newUITestAgent(nil), editor: NewEditor(),
					queue: make(chan func(), 1), quit: make(chan struct{}),
					clipboardRead: func() (clipboard.Content, error) {
						return clipboard.Content{Text: "hello\r\nworld"}, nil
					},
				}
				switch target {
				case "picker":
					a.popup = newPopup(popupList, "Pick", nil, nil)
				case "overlay search":
					overlay := newTwoPaneOverlay("Search", "", 0, nil, nil, nil)
					overlay.searching = true
					a.overlay = overlay
				}
				a.handleKey(tui.KeyEvent{Key: tui.KeyCtrl, Rune: 'v', Alt: alt})
				select {
				case fn := <-a.queue:
					fn()
				case <-time.After(time.Second):
					t.Fatal("paste shortcut was swallowed before reading the clipboard")
				}
				switch target {
				case "composer":
					if a.editor.Text() != "hello\nworld" {
						t.Fatalf("composer = %q", a.editor.Text())
					}
				case "picker":
					if a.popup.list.Query != "hello world" || a.editor.Text() != "" {
						t.Fatalf("picker = %q; hidden composer = %q", a.popup.list.Query, a.editor.Text())
					}
				case "overlay search":
					if a.overlay.(*twoPaneOverlay).list.Query != "hello world" || a.editor.Text() != "" {
						t.Fatal("paste did not stay in the focused overlay search")
					}
				}
			})
		}
	}
}

func TestDelayedClipboardDoesNotPasteIntoAnotherTarget(t *testing.T) {
	for _, target := range []string{"session", "popup", "overlay", "prompt"} {
		t.Run(target, func(t *testing.T) {
			started, release := make(chan struct{}), make(chan struct{})
			a := &App{
				agent: newUITestAgent(nil), editor: NewEditor(), sessionID: "first",
				queue: make(chan func(), 1), quit: make(chan struct{}),
				clipboardRead: func() (clipboard.Content, error) {
					close(started)
					<-release
					return clipboard.Content{Text: "first target only"}, nil
				},
			}
			a.pasteFromClipboard(false)
			<-started
			switch target {
			case "session":
				a.sessionID = "second"
			case "popup":
				a.popup = newPopup(popupList, "Pick", nil, nil)
			case "overlay":
				a.overlay = newTwoPaneOverlay("Search", "", 0, nil, nil, nil)
			case "prompt":
				a.askActive = true
				a.askResponse = make(chan string, 1)
			}
			close(release)
			select {
			case fn := <-a.queue:
				fn()
			case <-time.After(time.Second):
				t.Fatal("paste did not complete")
			}
			if a.editor.Text() != "" || (a.popup != nil && a.popup.list.Query != "") {
				t.Fatal("delayed clipboard text was inserted into another target")
			}
		})
	}
}

func TestApplyClipboardContentsShowsErrorsAndEmptyState(t *testing.T) {
	a := &App{}
	a.applyClipboard(clipboard.Content{}, "", errors.New("unavailable"))
	if a.toast == nil || a.toast.message != "Clipboard paste failed: unavailable" {
		t.Fatalf("error toast = %#v", a.toast)
	}

	a.applyClipboard(clipboard.Content{}, "", nil)
	if a.toast == nil || a.toast.message != "Clipboard is empty" {
		t.Fatalf("empty toast = %#v", a.toast)
	}
}

func TestLastAssistantTextIncludesAllVisibleBlocks(t *testing.T) {
	messages := []harness.Message{
		{Role: harness.RoleAssistant, Content: []harness.Content{{Text: "older"}}},
		{Role: harness.RoleAssistant, Content: []harness.Content{{ToolCall: &harness.ToolCall{Name: "read"}}}},
		{Role: harness.RoleAssistant, Content: []harness.Content{
			{Text: "first"},
			{Text: "secret", Hidden: true},
			{ToolCall: &harness.ToolCall{Name: "shell"}},
			{Text: "second"},
		}},
	}

	if got := lastAssistantText(messages); got != "firstsecond" {
		t.Fatalf("lastAssistantText() = %q", got)
	}
}

func TestLastAssistantTextSkipsToolOnlyMessage(t *testing.T) {
	messages := []harness.Message{
		{Role: harness.RoleAssistant, Content: []harness.Content{{Text: "answer"}}},
		{Role: harness.RoleAssistant, Content: []harness.Content{{ToolCall: &harness.ToolCall{Name: "read"}}}},
	}
	if got := lastAssistantText(messages); got != "answer" {
		t.Fatalf("lastAssistantText() = %q, want answer", got)
	}
}

func TestLastAssistantTextSkipsWhitespaceOnlyMessage(t *testing.T) {
	messages := []harness.Message{
		{Role: harness.RoleAssistant, Content: []harness.Content{{Text: "answer"}}},
		{Role: harness.RoleAssistant, Content: []harness.Content{{Text: " \n\t"}}},
	}
	if got := lastAssistantText(messages); got != "answer" {
		t.Fatalf("lastAssistantText() = %q, want answer", got)
	}
}

func TestCopyLastResponseUsesInjectedWriter(t *testing.T) {
	var written string
	a := &App{
		agent: newUITestAgent([]harness.Message{{
			Role:    harness.RoleAssistant,
			Content: []harness.Content{{Text: "first"}, {Text: "second"}},
		}}),
		clipboardWrite: func(text string) (bool, error) {
			written = text
			return true, nil
		},
		queue: make(chan func(), 1),
	}

	a.copyLastResponse()
	finishCopy(t, a)
	if written != "firstsecond" {
		t.Fatalf("copied text = %q", written)
	}
}

func TestCopyLastResponseShowsMissingResponse(t *testing.T) {
	a := &App{agent: newUITestAgent(nil)}
	a.copyLastResponse()
	if a.toast == nil || a.toast.message != "No assistant response to copy" {
		t.Fatalf("toast = %#v", a.toast)
	}
}

func TestCopyLastResponseShowsBackendError(t *testing.T) {
	a := &App{
		agent: newUITestAgent([]harness.Message{{
			Role: harness.RoleAssistant, Content: []harness.Content{{Text: "answer"}},
		}}),
		clipboardWrite: func(string) (bool, error) { return false, errors.New("unavailable") },
		queue:          make(chan func(), 1),
	}
	a.copyLastResponse()
	finishCopy(t, a)
	if a.toast == nil || a.toast.message != "Clipboard copy failed: unavailable" {
		t.Fatalf("toast = %#v", a.toast)
	}
}

func TestDetectFilePathsMultiFileFormats(t *testing.T) {
	dir := t.TempDir()
	imgOne := filepath.Join(dir, "one.png")
	imgTwo := filepath.Join(dir, "Screen Shot 2.png")
	if err := os.WriteFile(imgOne, []byte("one"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(imgTwo, []byte("two"), 0o600); err != nil {
		t.Fatal(err)
	}

	escapedTwo := strings.ReplaceAll(imgTwo, " ", `\ `)
	if got := detectFilePaths(imgOne+" "+escapedTwo, dir); !reflect.DeepEqual(got, []string{imgOne, imgTwo}) {
		t.Fatalf("escaped drag-and-drop paths = %#v, want %#v", got, []string{imgOne, imgTwo})
	}

	quoted := fmt.Sprintf("'%s' \"%s\"", imgOne, imgTwo)
	if got := detectFilePaths(quoted, dir); !reflect.DeepEqual(got, []string{imgOne, imgTwo}) {
		t.Fatalf("quoted paths = %#v, want %#v", got, []string{imgOne, imgTwo})
	}

	uriList := fmt.Sprintf("# comment\n%s\n%s\n", fileuri.FromPath(imgOne), fileuri.FromPath(imgTwo))
	if got := detectFilePaths(uriList, dir); !reflect.DeepEqual(got, []string{imgOne, imgTwo}) {
		t.Fatalf("uri-list paths = %#v, want %#v", got, []string{imgOne, imgTwo})
	}
}

func TestDroppedImageIsSentWithTheTextAndComesBackForEditing(t *testing.T) {
	a, _ := newQueueTestApp(t, 1)
	root := t.TempDir()
	a.agent.Workspace().RootPath = root
	path := filepath.Join(root, "diagram.png")
	if err := os.WriteFile(path, testPNG(t), 0o600); err != nil {
		t.Fatal(err)
	}

	a.editor.Insert("explain")
	a.handlePaste(path)
	a.submitInputIntent(code.TurnInputFollowUp)
	if a.editor.Text() != "" || len(a.editor.Images()) != 0 {
		t.Fatalf("the composer still has %q", a.editor.Text())
	}

	snapshot := a.turns.Snapshot("session")
	if len(snapshot.Inputs) != 2 {
		t.Fatalf("queued turns = %d, want 2", len(snapshot.Inputs))
	}
	const text = "explain [Image 1 · diagram.png]"
	input := snapshot.Inputs[1].Input
	if input.Display == nil || input.Display.Text != text || len(input.Content) != 2 || input.Content[0].Text != text {
		t.Fatalf("display %+v, content %+v", input.Display, input.Content)
	}
	if file := input.Content[1].File; file == nil || file.Name != "diagram.png" || !strings.HasPrefix(file.Data, "data:image/png;base64,") {
		t.Fatalf("file = %+v", file)
	}

	a.editQueuedInput(input)
	if a.editor.Text() != text || len(a.editor.Images()) != 1 || len(a.pendingFiles) != 0 {
		t.Fatalf("edits %q with %d images, files %v", a.editor.Text(), len(a.editor.Images()), a.pendingFiles)
	}
}

// finishCopy runs what the copy in the background leaves for the UI.
func finishCopy(t *testing.T, a *App) {
	t.Helper()
	a.copies.Wait()
	select {
	case fn := <-a.queue:
		fn()
	default:
		t.Fatal("copy told nothing")
	}
}

func testPNG(t *testing.T) []byte {
	t.Helper()
	var data bytes.Buffer
	if err := png.Encode(&data, image.NewNRGBA(image.Rect(0, 0, 2, 2))); err != nil {
		t.Fatal(err)
	}
	return data.Bytes()
}

func TestPasteClipboard(t *testing.T) {
	file := filepath.Join(t.TempDir(), "a file.txt")
	if err := os.WriteFile(file, []byte("text"), 0o600); err != nil {
		t.Fatal(err)
	}
	picture := testPNG(t)
	photo := filepath.Join(t.TempDir(), "photo.png")
	if err := os.WriteFile(photo, picture, 0o600); err != nil {
		t.Fatal(err)
	}
	for name, test := range map[string]struct {
		content       clipboard.Content
		err           error
		text, toast   string
		images, files int
		quietly       bool // also pasted if the terminal sent an empty paste
	}{
		"text":           {content: clipboard.Content{Text: "text"}, text: "text"},
		"image":          {content: clipboard.Content{Image: picture}, text: "[Image 1] ", images: 1, quietly: true},
		"image and text": {content: clipboard.Content{Text: "a\tb", Image: picture}, text: "[Image 1] a\tb", images: 1, quietly: true},
		"file":           {content: clipboard.Content{Files: []string{file}}, files: 1, quietly: true},
		"image file":     {content: clipboard.Content{Files: []string{file, photo}}, text: "[Image 1 · " + photo + "] ", images: 1, files: 1, quietly: true},
		"broken image":   {content: clipboard.Content{Image: []byte("text")}, toast: "Clipboard paste failed: read image: unsupported image format \"\""},
		"nothing":        {toast: "Clipboard is empty"},
		"error":          {err: errors.New("unavailable"), toast: "Clipboard paste failed: unavailable"},
		"remote":         {err: clipboard.ErrRemote, toast: "This clipboard is on another machine; paste with your terminal instead"},
	} {
		for _, empty := range []bool{false, true} {
			t.Run(fmt.Sprintf("%s/empty paste=%t", name, empty), func(t *testing.T) {
				a := &App{
					agent: newUITestAgent(nil), editor: NewEditor(),
					queue: make(chan func(), 1), quit: make(chan struct{}),
					clipboardRead: func() (clipboard.Content, error) { return test.content, test.err },
				}
				if empty {
					a.handleEvent(tui.PasteEvent{})
				} else {
					a.handleKey(tui.KeyEvent{Key: tui.KeyCtrl, Rune: 'v'})
				}
				select {
				case fn := <-a.queue:
					fn()
				case <-time.After(time.Second):
					t.Fatal("clipboard was not read")
				}
				want := test
				if empty && !test.quietly {
					want.text, want.toast = "", ""
				}
				toast := ""
				if a.toast != nil {
					toast = a.toast.message
				}
				if a.editor.Text() != want.text || len(a.editor.Images()) != want.images || len(a.pendingFiles) != want.files || toast != want.toast {
					t.Errorf("text %q, %d images, %d files, toast %q; want %+v", a.editor.Text(), len(a.editor.Images()), len(a.pendingFiles), toast, want)
				}
			})
		}
	}
}

func TestCopyDoesNotHoldUpTheScreen(t *testing.T) {
	started, release := make(chan struct{}, 1), make(chan struct{})
	var written []string
	a := &App{
		queue: make(chan func(), 4), quit: make(chan struct{}),
		clipboardWrite: func(text string) (bool, error) {
			started <- struct{}{}
			<-release
			written = append(written, text)
			return false, nil
		},
	}
	a.copyTextToClipboard("first")
	<-started
	// These wait for the first, and only the last of them still matters.
	a.copyTextToClipboard("second")
	a.copyTextToClipboard("third")
	if a.toast != nil {
		t.Fatalf("toast before the copy is done: %q", a.toast.message)
	}
	close(release)
	a.copies.Wait()
	if !reflect.DeepEqual(written, []string{"first", "third"}) {
		t.Errorf("written = %q", written)
	}
	for len(a.queue) > 0 {
		(<-a.queue)()
	}
	if a.toast == nil || a.toast.message != "Asked the terminal to copy" {
		t.Errorf("toast = %#v", a.toast)
	}
}
