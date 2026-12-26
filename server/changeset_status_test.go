package server

import (
	"encoding/json"
	"testing"

	"github.com/adrianliechti/wingman-agent/pkg/changes"
	types "github.com/microsoft/agent-host-protocol/clients/go/ahptypes"
)

func TestChangesetCountsHeaderLikeContentOnlyInsideHunks(t *testing.T) {
	p := reviewWorkspaceChangesetHost(t, t.TempDir())
	state, err := p.buildChangeset([]changes.FileDiff{{
		Path: "a.txt", Status: changes.StatusModified,
		Original: "--old\n", Modified: "++new\n",
		Patch: "--- a/a.txt\n+++ b/a.txt\n@@ -1 +1 @@\n---old\n+++new\n",
	}}, nil)
	if err != nil {
		t.Fatal(err)
	}
	stats := state.state.Files[0].Edit.Diff
	if *stats.Added != 1 || *stats.Removed != 1 {
		t.Fatalf("got +%d -%d, expected +1 -1", *stats.Added, *stats.Removed)
	}
}

func TestAHPChangesetActivityUsesReleasedStatusFlags(t *testing.T) {
	h := reviewWorkspaceChangesetHost(t, t.TempDir())
	diffs := []changes.FileDiff{{Path: "a.txt", Status: changes.StatusModified, Original: "old\n", Modified: "new\n"}}
	var nonce string
	for _, editing := range []bool{false, true, false} {
		state, err := h.buildChangeset(diffs, map[string]bool{"a.txt": editing})
		if err != nil {
			t.Fatal(err)
		}
		file := state.state.Files[0]
		if file.Status == nil || file.Status.Has(types.ChangesetFileStatusEditing) != editing {
			t.Fatalf("editing=%v: wrong activity flags: %+v", editing, file.Status)
		}
		if nonce != "" && *file.Nonce != nonce {
			t.Fatal("activity alone changed the content nonce")
		}
		nonce = *file.Nonce
		wire, err := json.Marshal(file)
		if err != nil {
			t.Fatal(err)
		}
		var object map[string]json.RawMessage
		if err := json.Unmarshal(wire, &object); err != nil {
			t.Fatal(err)
		}
		if object["status"] == nil || object["isEditing"] != nil {
			t.Fatalf("draft field used instead of released status: %s", wire)
		}
	}
}
