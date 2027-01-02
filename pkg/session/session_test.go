package session

import (
	"encoding/json"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/adrianliechti/wingman-agent/pkg/harness"
	"github.com/adrianliechti/wingman-agent/pkg/vfs"
)

func userMsg(text string) harness.Message {
	return harness.Message{Role: harness.RoleUser, Content: []harness.Content{{Text: text}}}
}

func assistantMsg(text string) harness.Message {
	return harness.Message{Role: harness.RoleAssistant, Content: []harness.Content{{Text: text}}}
}

func fileLines(t *testing.T, path string) []string {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return strings.Split(strings.TrimSpace(string(data)), "\n")
}

func TestSaveLoadRoundTrip(t *testing.T) {
	dir := t.TempDir()

	state := harness.State{
		Messages: []harness.Message{userMsg("hello world"), assistantMsg("hi")},
		Usage:    harness.Usage{InputTokens: 10, OutputTokens: 5},
	}

	if err := Save(dir, "s1", state); err != nil {
		t.Fatal(err)
	}

	s, err := Load(dir, "s1")
	if err != nil {
		t.Fatal(err)
	}

	if s.ID != "s1" {
		t.Errorf("id = %q", s.ID)
	}
	if s.Title != "hello world" {
		t.Errorf("title = %q", s.Title)
	}
	if len(s.State.Messages) != 2 {
		t.Fatalf("messages = %d", len(s.State.Messages))
	}
	if s.State.Usage != state.Usage {
		t.Errorf("usage = %+v", s.State.Usage)
	}
	if s.CreatedAt.IsZero() {
		t.Error("created_at is zero")
	}
}

func TestSaveAppends(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "s1.jsonl")

	state := harness.State{Messages: []harness.Message{userMsg("first")}}
	if err := Save(dir, "s1", state); err != nil {
		t.Fatal(err)
	}

	state.Messages = append(state.Messages, assistantMsg("reply"), userMsg("more"))
	if err := Save(dir, "s1", state); err != nil {
		t.Fatal(err)
	}

	lines := fileLines(t, path)

	var metas, messages int
	for _, line := range lines {
		var r record
		if err := json.Unmarshal([]byte(line), &r); err != nil {
			t.Fatalf("invalid line %q: %v", line, err)
		}
		switch r.Type {
		case "meta":
			metas++
		case "event":
			if r.Event != nil && r.Event.Type == harness.EventMessage {
				messages++
			}
		}
	}

	if metas != 1 || messages != 3 {
		t.Errorf("metas=%d messages=%d", metas, messages)
	}

	s, err := Load(dir, "s1")
	if err != nil {
		t.Fatal(err)
	}
	if len(s.State.Messages) != 3 {
		t.Errorf("messages = %d", len(s.State.Messages))
	}
}

func TestSaveAppendsContextCheckpointWithoutRewritingHistory(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "s1.jsonl")

	state := harness.State{Messages: []harness.Message{userMsg("first"), assistantMsg("reply")}}
	if err := Save(dir, "s1", state); err != nil {
		t.Fatal(err)
	}

	state.Context = []harness.Message{userMsg("summary"), userMsg("recent")}
	state.ContextSet = true
	if err := Save(dir, "s1", state); err != nil {
		t.Fatal(err)
	}

	lines := fileLines(t, path)
	if len(lines) != 4 {
		t.Errorf("lines = %d, want 4 (meta + 2 messages + checkpoint)", len(lines))
	}

	s, err := Load(dir, "s1")
	if err != nil {
		t.Fatal(err)
	}
	if len(s.State.Messages) != 2 {
		t.Errorf("messages = %d", len(s.State.Messages))
	}
	if s.State.Messages[0].Content[0].Text != "first" {
		t.Errorf("first message = %q", s.State.Messages[0].Content[0].Text)
	}
	if len(s.State.Context) != 2 || s.State.Context[0].Content[0].Text != "summary" {
		t.Fatalf("context checkpoint was not restored: %#v", s.State.Context)
	}
}

func TestLegacyMigration(t *testing.T) {
	dir := t.TempDir()

	legacy := Session{
		ID:        "old",
		Title:     "Saved title",
		CreatedAt: time.Now().Add(-time.Hour),
		UpdatedAt: time.Now().Add(-time.Hour),
		State: harness.State{
			Messages: []harness.Message{userMsg("legacy message")},
			Usage:    harness.Usage{InputTokens: 1},
		},
	}
	data, _ := json.Marshal(legacy)
	if err := os.WriteFile(filepath.Join(dir, "old.json"), data, 0644); err != nil {
		t.Fatal(err)
	}

	s, err := Load(dir, "old")
	if err != nil {
		t.Fatal(err)
	}
	if len(s.State.Messages) != 1 {
		t.Fatalf("messages = %d", len(s.State.Messages))
	}

	s.State.Messages = append(s.State.Messages, assistantMsg("reply"))
	if err := Save(dir, "old", s.State); err != nil {
		t.Fatal(err)
	}

	if _, err := os.Stat(filepath.Join(dir, "old.json")); !os.IsNotExist(err) {
		t.Error("legacy file not removed")
	}

	migrated, err := Load(dir, "old")
	if err != nil {
		t.Fatal(err)
	}
	if len(migrated.State.Messages) != 2 {
		t.Errorf("messages = %d", len(migrated.State.Messages))
	}
	if migrated.Title != legacy.Title {
		t.Errorf("migrated title = %q, want %q", migrated.Title, legacy.Title)
	}
	if migrated.CreatedAt.Sub(legacy.CreatedAt).Abs() > time.Second {
		t.Errorf("created_at not preserved: %v != %v", migrated.CreatedAt, legacy.CreatedAt)
	}
}

func TestLegacyJSONLMigrationIsolatedAndOneWay(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "old-lines.jsonl")
	created := time.Now().Add(-2 * time.Hour).UTC().Round(time.Second)
	f, err := os.Create(path)
	if err != nil {
		t.Fatal(err)
	}
	enc := json.NewEncoder(f)
	message := userMsg("legacy jsonl")
	usage := harness.Usage{InputTokens: 7}
	for _, r := range []legacyRecord{
		{Type: "meta", ID: "old-lines", Title: "Saved JSONL title", CreatedAt: &created},
		{Type: "message", Message: &message},
		{Type: "state", Usage: &usage},
	} {
		if err := enc.Encode(r); err != nil {
			t.Fatal(err)
		}
	}
	if err := f.Close(); err != nil {
		t.Fatal(err)
	}

	loaded, err := Load(dir, "old-lines")
	if err != nil {
		t.Fatal(err)
	}
	if len(loaded.State.Messages) != 1 || loaded.State.Usage.InputTokens != 7 {
		t.Fatalf("migrated state = %#v", loaded.State)
	}
	if loaded.Title != "Saved JSONL title" {
		t.Errorf("migrated title = %q", loaded.Title)
	}
	if loaded.CreatedAt.Sub(created).Abs() > time.Second {
		t.Fatalf("created_at = %v, want %v", loaded.CreatedAt, created)
	}

	lines := fileLines(t, path)
	for i, line := range lines {
		var r record
		if err := json.Unmarshal([]byte(line), &r); err != nil {
			t.Fatal(err)
		}
		if i == 0 {
			if r.Type != "meta" || r.Version != journalVersion {
				t.Fatalf("migrated header = %#v", r)
			}
			continue
		}
		if r.Type != "event" || r.Event == nil {
			t.Fatalf("legacy record survived migration: %#v", r)
		}
	}
}

func TestNewerJournalIsLeftIntact(t *testing.T) {
	dir := t.TempDir()
	path := sessionPath(dir, "future")
	header := `{"type":"meta","version":` + strconv.Itoa(journalVersion+1) + `,"id":"future","created_at":"2025-09-16T12:00:00Z","title":"Saved title"}` + "\n"
	if err := os.WriteFile(path, []byte(header), 0644); err != nil {
		t.Fatal(err)
	}
	if sessions, err := List(dir); err != nil || len(sessions) != 0 {
		t.Errorf("listing unsupported journal = %v, %v", sessions, err)
	}
	if _, err := Load(dir, "future"); err == nil {
		t.Error("loaded a newer journal")
	}
	if _, err := OpenJournal(dir, "future"); err == nil {
		t.Error("opened a newer journal for writing")
	}
	if data, err := os.ReadFile(path); err != nil || string(data) != header {
		t.Errorf("journal after opening = %s, %v", data, err)
	}
}

func TestConcurrentLegacySessionLoads(t *testing.T) {
	dir := t.TempDir()
	data, err := json.Marshal(Session{ID: "old", State: harness.State{Messages: []harness.Message{userMsg("first prompt")}}})
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "old.json"), data, 0644); err != nil {
		t.Fatal(err)
	}

	const readers = 8
	start := make(chan struct{})
	done := make(chan error, readers)
	for range readers {
		go func() {
			<-start
			_, err := Load(dir, "old")
			done <- err
		}()
	}
	close(start)
	for range readers {
		if err := <-done; err != nil {
			t.Error(err)
		}
	}
}

func TestSessionTitleUsesVisibleTextAndWholeCharacters(t *testing.T) {
	dir := t.TempDir()
	message := harness.Message{Role: harness.RoleUser, Content: []harness.Content{
		{Text: "Background context", Hidden: true}, {Text: strings.Repeat("界", 30)},
	}}
	if err := Save(dir, "chat", harness.State{Messages: []harness.Message{message}}); err != nil {
		t.Fatal(err)
	}
	sessions, err := List(dir)
	if err != nil || len(sessions) != 1 || sessions[0].Title != strings.Repeat("界", 25)+"..." {
		t.Fatalf("listed sessions = %+v, %v", sessions, err)
	}
}

func TestOpenJournalRepairsIncompleteFinalRecord(t *testing.T) {
	dir := t.TempDir()
	state := harness.State{Messages: []harness.Message{userMsg("first")}}
	if err := Save(dir, "repair", state); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, "repair.jsonl")
	f, err := os.OpenFile(path, os.O_APPEND|os.O_WRONLY, 0644)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.WriteString(`{"type":"event","event":`); err != nil {
		t.Fatal(err)
	}
	if err := f.Close(); err != nil {
		t.Fatal(err)
	}

	journalCoordinators.Delete(journalKey{vfs.Host, filepath.Clean(path)}) // simulate a new process
	j, err := OpenJournal(dir, "repair")
	if err != nil {
		t.Fatal(err)
	}
	message := assistantMsg("second")
	if err := j.AppendEvents([]harness.RuntimeEvent{{
		Sequence: 2, ID: "second", Type: harness.EventMessage, At: time.Now().UTC(), Message: &message,
	}}); err != nil {
		t.Fatal(err)
	}
	loaded, err := Load(dir, "repair")
	if err != nil {
		t.Fatal(err)
	}
	if len(loaded.State.Messages) != 2 || loaded.State.Messages[1].Content[0].Text != "second" {
		t.Fatalf("repaired messages = %#v", loaded.State.Messages)
	}
}

func TestList(t *testing.T) {
	dir := t.TempDir()

	if err := Save(dir, "a", harness.State{Messages: []harness.Message{userMsg("session a")}}); err != nil {
		t.Fatal(err)
	}

	legacy := Session{ID: "b", Title: "session b", CreatedAt: time.Now(), UpdatedAt: time.Now()}
	legacy.State.Messages = []harness.Message{userMsg("session b")}
	data, _ := json.Marshal(legacy)
	if err := os.WriteFile(filepath.Join(dir, "b.json"), data, 0644); err != nil {
		t.Fatal(err)
	}

	sessions, err := List(dir)
	if err != nil {
		t.Fatal(err)
	}
	if len(sessions) != 2 {
		t.Fatalf("sessions = %d", len(sessions))
	}

	titles := map[string]string{}
	for _, s := range sessions {
		titles[s.ID] = s.Title
	}
	if titles["a"] != "session a" || titles["b"] != "session b" {
		t.Errorf("titles = %v", titles)
	}
}

func TestDelete(t *testing.T) {
	dir := t.TempDir()

	if err := Save(dir, "s1", harness.State{Messages: []harness.Message{userMsg("hi")}}); err != nil {
		t.Fatal(err)
	}

	if err := Delete(dir, "s1"); err != nil {
		t.Fatal(err)
	}

	if _, err := Load(dir, "s1"); err == nil {
		t.Error("expected error loading deleted session")
	}

	if err := Save(dir, "s1", harness.State{Messages: []harness.Message{userMsg("again")}}); err != nil {
		t.Fatal(err)
	}

	s, err := Load(dir, "s1")
	if err != nil {
		t.Fatal(err)
	}
	if len(s.State.Messages) != 1 {
		t.Errorf("messages = %d", len(s.State.Messages))
	}
}

func TestSessionIDCannotEscapeStorageDirectory(t *testing.T) {
	dir := t.TempDir()
	for _, id := range []string{"", ".", "..", "../outside", `..\\outside`, "/absolute"} {
		t.Run(strings.ReplaceAll(id, "/", "_"), func(t *testing.T) {
			if _, err := ArtifactDir(dir, id); err == nil {
				t.Fatalf("ArtifactDir accepted %q", id)
			}
			if _, err := OpenJournal(dir, id); err == nil {
				t.Fatalf("OpenJournal accepted %q", id)
			}
			if err := Save(dir, id, harness.State{Messages: []harness.Message{userMsg("unsafe")}}); err == nil {
				t.Fatalf("Save accepted %q", id)
			}
			if _, err := Load(dir, id); err == nil {
				t.Fatalf("Load accepted %q", id)
			}
			if err := Delete(dir, id); err == nil {
				t.Fatalf("Delete accepted %q", id)
			}
		})
	}
}

func TestFork(t *testing.T) {
	dir := t.TempDir()
	state := harness.State{Messages: []harness.Message{userMsg("hello world"), assistantMsg("hi")}}
	if err := Save(dir, "s1", state); err != nil {
		t.Fatal(err)
	}
	sourceArtifacts, err := ArtifactDir(dir, "s1")
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(sourceArtifacts, 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(sourceArtifacts, "tasks.json"), []byte("{}"), 0644); err != nil {
		t.Fatal(err)
	}
	before, err := os.ReadFile(filepath.Join(dir, "s1.jsonl"))
	if err != nil {
		t.Fatal(err)
	}

	if err := Fork(dir, "s1", "s2", ""); err != nil {
		t.Fatal(err)
	}

	forked, err := Load(dir, "s2")
	if err != nil {
		t.Fatal(err)
	}
	if forked.ID != "s2" || forked.Title != "Fork of hello world" {
		t.Fatalf("forked = %q %q", forked.ID, forked.Title)
	}
	if len(forked.State.Messages) != 2 || forked.State.Messages[1].Content[0].Text != "hi" {
		t.Fatalf("forked messages = %+v", forked.State.Messages)
	}
	after, err := os.ReadFile(filepath.Join(dir, "s1.jsonl"))
	if err != nil {
		t.Fatal(err)
	}
	if string(before) != string(after) {
		t.Fatal("fork modified the source journal")
	}
	forkArtifacts, err := ArtifactDir(dir, "s2")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(forkArtifacts); !os.IsNotExist(err) {
		t.Fatalf("fork copied sidecar artifacts: %v", err)
	}

	forked.State.Messages = append(forked.State.Messages, userMsg("diverge"))
	if err := Save(dir, "s2", forked.State); err != nil {
		t.Fatal(err)
	}
	if reloaded, err := Load(dir, "s2"); err != nil || len(reloaded.State.Messages) != 3 || reloaded.Title != "Fork of hello world" {
		t.Fatalf("reloaded fork = %+v, %v", reloaded, err)
	}
	if source, err := Load(dir, "s1"); err != nil || len(source.State.Messages) != 2 {
		t.Fatalf("source after fork append = %+v, %v", source, err)
	}

	sessions, err := List(dir)
	if err != nil {
		t.Fatal(err)
	}
	titles := map[string]string{}
	for _, s := range sessions {
		titles[s.ID] = s.Title
	}
	if titles["s1"] != "hello world" || titles["s2"] != "Fork of hello world" {
		t.Fatalf("titles = %v", titles)
	}
}

func TestForkTitleAndErrors(t *testing.T) {
	dir := t.TempDir()
	if err := Save(dir, "s1", harness.State{Messages: []harness.Message{userMsg("hello")}}); err != nil {
		t.Fatal(err)
	}

	if err := Fork(dir, "s1", "s2", "Try another approach"); err != nil {
		t.Fatal(err)
	}
	if s, err := Load(dir, "s2"); err != nil || s.Title != "Try another approach" {
		t.Fatalf("titled fork = %q, %v", s.Title, err)
	}

	if err := Fork(dir, "s1", "s2", ""); err == nil {
		t.Fatal("fork overwrote an existing session")
	}
	if err := os.WriteFile(filepath.Join(dir, "legacy.json"), []byte(`{"id":"legacy","title":"Original title"}`), 0644); err != nil {
		t.Fatal(err)
	}
	if err := Fork(dir, "s1", "legacy", ""); err == nil {
		t.Fatal("fork replaced a legacy session")
	}
	if err := os.Mkdir(filepath.Join(dir, "pending.data"), 0755); err != nil {
		t.Fatal(err)
	}
	if err := Fork(dir, "s1", "pending", ""); err == nil {
		t.Fatal("fork reused another session's sidecars")
	}
	if err := Fork(dir, "missing", "s3", ""); err == nil {
		t.Fatal("fork of a missing session succeeded")
	}
	if err := Fork(dir, "s1", "../escape", ""); err == nil {
		t.Fatal("fork accepted an invalid session ID")
	}
}

func TestForkThroughEndsWithTheInputsTurn(t *testing.T) {
	dir := t.TempDir()
	var events []harness.RuntimeEvent
	add := func(e harness.RuntimeEvent) {
		e.Sequence = uint64(len(events) + 1)
		e.ID = "event-" + strconv.FormatUint(e.Sequence, 10)
		e.At = time.Now().UTC()
		events = append(events, e)
	}
	for _, input := range []string{"a", "b"} {
		add(harness.RuntimeEvent{Type: harness.EventTurnStarted, TurnID: "turn-" + input})
		add(harness.RuntimeEvent{Type: harness.EventMessage, Message: &harness.Message{Role: harness.RoleUser, InputID: input, Content: []harness.Content{{Text: "ask " + input}}}})
		add(harness.RuntimeEvent{Type: harness.EventMessage, Message: &harness.Message{Role: harness.RoleAssistant, Content: []harness.Content{{Text: "answer " + input}}}})
		add(harness.RuntimeEvent{Type: harness.EventTurnTerminal, TurnID: "turn-" + input, Terminal: &harness.RuntimeTerminal{Status: harness.RuntimeCompleted}})
	}
	if err := Save(dir, "s1", harness.State{Events: events}); err != nil {
		t.Fatal(err)
	}
	if err := ForkThrough(dir, "s1", "s2", "", "a"); err != nil {
		t.Fatal(err)
	}
	forked, err := Load(dir, "s2")
	if err != nil {
		t.Fatal(err)
	}
	if len(forked.State.Messages) != 2 || forked.State.Messages[1].Content[0].Text != "answer a" {
		t.Fatalf("forked messages = %+v", forked.State.Messages)
	}
	if err := ForkThrough(dir, "s1", "s3", "", "missing"); err == nil {
		t.Fatal("fork through an unknown input succeeded")
	}
}

func TestTruncateKeepsTheJournalThroughAnInputsTurn(t *testing.T) {
	dir := t.TempDir()
	var events []harness.RuntimeEvent
	add := func(e harness.RuntimeEvent) {
		e.Sequence = uint64(len(events) + 1)
		e.ID = "event-" + strconv.FormatUint(e.Sequence, 10)
		e.At = time.Now().UTC()
		events = append(events, e)
	}
	turn := func(input string) {
		add(harness.RuntimeEvent{Type: harness.EventTurnStarted, TurnID: "turn-" + input})
		add(harness.RuntimeEvent{Type: harness.EventMessage, Message: &harness.Message{Role: harness.RoleUser, InputID: input, Content: []harness.Content{{Text: "ask " + input}}}})
		add(harness.RuntimeEvent{Type: harness.EventMessage, Message: &harness.Message{Role: harness.RoleAssistant, Content: []harness.Content{{Text: "answer " + input}}}})
		add(harness.RuntimeEvent{Type: harness.EventTurnTerminal, TurnID: "turn-" + input, Terminal: &harness.RuntimeTerminal{Status: harness.RuntimeCompleted}})
	}
	for _, input := range []string{"a", "b", "c"} {
		turn(input)
	}
	if err := Save(dir, "s1", harness.State{Events: events}); err != nil {
		t.Fatal(err)
	}
	before, err := Load(dir, "s1")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := Truncate(dir, "s1", "missing"); err == nil {
		t.Fatal("truncating after an unknown input succeeded")
	}
	if _, err := Truncate(dir, "s1", "b"); err != nil {
		t.Fatal(err)
	}
	cut, err := Load(dir, "s1")
	if err != nil {
		t.Fatal(err)
	}
	if len(cut.State.Messages) != 4 || cut.State.Messages[3].Content[0].Text != "answer b" || !cut.CreatedAt.Equal(before.CreatedAt) || cut.Title != before.Title {
		t.Fatalf("truncated session = %+v", cut)
	}
	// The journal continues after the last event it kept.
	events = events[:8]
	turn("d")
	if err := Save(dir, "s1", harness.State{Events: events}); err != nil {
		t.Fatal(err)
	}
	if continued, err := Load(dir, "s1"); err != nil || len(continued.State.Messages) != 6 || continued.State.Messages[5].Content[0].Text != "answer d" {
		t.Fatalf("continued session = %+v, %v", continued.State.Messages, err)
	}
	if _, err := Truncate(dir, "s1", ""); err != nil {
		t.Fatal(err)
	}
	if empty, err := Load(dir, "s1"); err != nil || len(empty.State.Events) != 0 || !empty.CreatedAt.Equal(before.CreatedAt) {
		t.Fatalf("cleared session = %+v, %v", empty, err)
	}
	// A session that never recorded anything has nothing to clear.
	if _, err := Truncate(dir, "fresh", ""); err != nil {
		t.Fatal(err)
	}
}

// An input is found by its last message: context recorded with it comes first,
// and a task result's input is hidden itself.
func TestTruncateFindsHiddenInputsAndTheirContext(t *testing.T) {
	var events []harness.RuntimeEvent
	add := func(e harness.RuntimeEvent) {
		e.Sequence = uint64(len(events) + 1)
		events = append(events, e)
	}
	user := func(input, text string, hidden bool) {
		add(harness.RuntimeEvent{Type: harness.EventMessage, Message: &harness.Message{Role: harness.RoleUser, InputID: input, Hidden: hidden, Content: []harness.Content{{Text: text, Hidden: hidden}}}})
	}
	turn := func(input string, body func()) {
		add(harness.RuntimeEvent{Type: harness.EventTurnStarted, TurnID: "turn-" + input})
		body()
		add(harness.RuntimeEvent{Type: harness.EventMessage, Message: &harness.Message{Role: harness.RoleAssistant, Content: []harness.Content{{Text: "answer " + input}}}})
		add(harness.RuntimeEvent{Type: harness.EventTurnTerminal, TurnID: "turn-" + input, Terminal: &harness.RuntimeTerminal{Status: harness.RuntimeCompleted}})
	}
	turn("a", func() { user("a", "an attached chat", true); user("a", "ask a", false) })
	turn("task", func() { user("task", "a task finished", true) })
	turn("b", func() { user("b", "ask b", false) })
	for input, kept := range map[string]int{"a": 5, "task": 9} {
		cut, ok := cutThrough(events, input)
		if !ok || len(cut) != kept {
			t.Fatalf("cut through %s kept %d of %d events", input, len(cut), len(events))
		}
	}
}

func TestSessionsAreReadableOnlyByTheirUser(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("Windows has no permission bits")
	}
	dir := filepath.Join(t.TempDir(), "sessions")
	journal, err := OpenJournal(dir, "private")
	if err != nil {
		t.Fatal(err)
	}
	if err := journal.AppendEvents([]harness.RuntimeEvent{{Sequence: 1}}); err != nil {
		t.Fatal(err)
	}
	for path, want := range map[string]os.FileMode{dir: 0700, sessionPath(dir, "private"): 0600} {
		if info, err := os.Stat(path); err != nil || info.Mode().Perm() != want {
			t.Errorf("%s: %v %v, want %v", path, info, err, want)
		}
	}
}
