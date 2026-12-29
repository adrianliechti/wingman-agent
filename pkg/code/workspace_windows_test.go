package code

import (
	"path/filepath"
	"testing"

	"github.com/adrianliechti/wingman-agent/internal/testenv"
)

func TestDriveRootProjectState(t *testing.T) {
	projects := filepath.Join(testenv.WingmanHome(t), "projects")
	c, d := ProjectStateDir(`C:\`), ProjectStateDir(`D:\`)
	if c == d || filepath.Dir(c) != projects || filepath.Dir(d) != projects {
		t.Fatalf("expected separate project folders for drive roots, got %q and %q", c, d)
	}
	if got := ProjectStateDir("c:/"); got != c {
		t.Errorf("same drive used different project folders: %q and %q", c, got)
	}
}
