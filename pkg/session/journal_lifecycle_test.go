package session

import (
	"bytes"
	"os"
	"testing"

	"github.com/adrianliechti/wingman-agent/pkg/harness"
	"github.com/adrianliechti/wingman-agent/pkg/vfs"
)

func TestDeletedJournalRejectsLateWrites(t *testing.T) {
	dir := t.TempDir()
	j, err := OpenJournal(dir, "deleted")
	if err != nil {
		t.Fatal(err)
	}
	message := userMsg("original")
	if err := j.AppendEvents([]harness.RuntimeEvent{{ID: "first", Sequence: 1, Type: harness.EventMessage, Message: &message}}); err != nil {
		t.Fatal(err)
	}
	if err := Delete(dir, "deleted"); err != nil {
		t.Fatal(err)
	}
	late := []harness.RuntimeEvent{{ID: "late", Sequence: 2, Type: harness.EventMessage, Message: &message}}
	if err := j.AppendEvents(late); err == nil {
		t.Error("deleted journal accepted a late write")
	}
	if _, err := os.Stat(sessionPath(dir, "deleted")); !os.IsNotExist(err) {
		t.Fatalf("deleted journal was recreated: %v", err)
	}
	// Reusing the ID is allowed, but writers from its previous lifetime must
	// never append into the replacement journal.
	if err := Save(dir, "deleted", harness.State{Messages: []harness.Message{userMsg("replacement")}}); err != nil {
		t.Fatal(err)
	}
	if err := j.AppendEvents(late); err == nil {
		t.Error("stale writer appended into a replacement journal")
	}
	loaded, err := Load(dir, "deleted")
	if err != nil || len(loaded.State.Messages) != 1 || loaded.State.Messages[0].Content[0].Text != "replacement" {
		t.Fatalf("replacement journal changed: %+v, %v", loaded, err)
	}
}

func TestJournalPreservesCompleteRecordWithoutFinalNewline(t *testing.T) {
	dir, id := t.TempDir(), "no-final-newline"
	if err := Save(dir, id, harness.State{Messages: []harness.Message{userMsg("first"), userMsg("second")}}); err != nil {
		t.Fatal(err)
	}
	path := sessionPath(dir, id)
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, bytes.TrimSuffix(data, []byte{'\n'}), 0644); err != nil {
		t.Fatal(err)
	}
	// Simulate reopening after a process restart.
	journalCoordinators.Delete(journalKey{vfs.Host, path})
	loaded, err := Load(dir, id)
	if err != nil || len(loaded.State.Messages) != 2 {
		t.Fatalf("load before append = %+v, %v", loaded, err)
	}
	j, err := OpenJournal(dir, id)
	if err != nil {
		t.Fatal(err)
	}
	message := userMsg("third")
	sequence := loaded.State.Events[len(loaded.State.Events)-1].Sequence + 1
	if err := j.AppendEvents([]harness.RuntimeEvent{{ID: "third", Sequence: sequence, Type: harness.EventMessage, Message: &message}}); err != nil {
		t.Fatal(err)
	}
	loaded, err = Load(dir, id)
	if err != nil || len(loaded.State.Messages) != 3 || loaded.State.Messages[1].Content[0].Text != "second" {
		t.Fatalf("complete final record was lost: %+v, %v", loaded, err)
	}
}

func TestIndependentStoresCoordinatePerFilesystem(t *testing.T) {
	files := vfs.NewMemory()
	a, b := NewStore(files, "/sessions"), NewStore(files, "/sessions")
	other := NewStore(vfs.NewMemory(), "/sessions")
	id := "same"
	open := func(store *Store) *Journal {
		t.Helper()
		j, err := store.OpenJournal(id)
		if err != nil {
			t.Fatal(err)
		}
		return j
	}
	appendMessage := func(j *Journal, seq uint64, text string) error {
		msg := userMsg(text)
		return j.AppendEvents([]harness.RuntimeEvent{{ID: text, Sequence: seq, Type: harness.EventMessage, Message: &msg}})
	}
	first, second := open(a), open(b)
	if err := appendMessage(first, 1, "one"); err != nil {
		t.Fatal(err)
	}
	if err := appendMessage(second, 2, "two"); err != nil {
		t.Fatal(err)
	}
	independent := open(other)
	if err := appendMessage(independent, 1, "independent"); err != nil {
		t.Fatal(err)
	}
	if err := NewStore(files, "/sessions").Delete(id); err != nil {
		t.Fatal(err)
	}
	if err := appendMessage(first, 3, "late"); err == nil {
		t.Fatal("detached deletion did not invalidate previous writers")
	}
	if err := appendMessage(independent, 2, "still here"); err != nil {
		t.Fatalf("unrelated filesystem affected: %v", err)
	}
	if err := appendMessage(open(a), 1, "replacement"); err != nil {
		t.Fatal(err)
	}
	if err := appendMessage(second, 3, "late"); err == nil {
		t.Fatal("appended to the replacement journal")
	}
	for store, want := range map[*Store]string{a: "replacement", b: "replacement", other: "independent"} {
		loaded, err := store.Load(id)
		if err != nil || len(loaded.State.Messages) == 0 || loaded.State.Messages[0].Content[0].Text != want {
			t.Fatalf("journal = %+v, %v, want %q", loaded, err, want)
		}
	}
}
