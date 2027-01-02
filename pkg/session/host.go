package session

import (
	"github.com/adrianliechti/wingman-agent/pkg/harness"
	"github.com/adrianliechti/wingman-agent/pkg/vfs"
)

// These path-based entry points operate on the host. Embedders use a Store.
func OpenJournal(dir, id string) (*Journal, error) {
	return NewStore(vfs.Host, dir).OpenJournal(id)
}

func Save(dir, id string, state harness.State) error {
	return NewStore(vfs.Host, dir).Save(id, state)
}

func Load(dir, id string) (Session, error) {
	return NewStore(vfs.Host, dir).Load(id)
}

func List(dir string) ([]Session, error) { return NewStore(vfs.Host, dir).List() }

func Exists(dir, id string) (bool, error) { return NewStore(vfs.Host, dir).Exists(id) }

func Fork(dir, id, newID, title string) error {
	return NewStore(vfs.Host, dir).Fork(id, newID, title)
}

func ForkThrough(dir, id, newID, title, inputID string) error {
	return NewStore(vfs.Host, dir).ForkThrough(id, newID, title, inputID)
}

func Truncate(dir, id, inputID string) (harness.State, error) {
	return NewStore(vfs.Host, dir).Truncate(id, inputID)
}

func Delete(dir, id string) error { return NewStore(vfs.Host, dir).Delete(id) }
