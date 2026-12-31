package code

import (
	"strings"
	"testing"

	"github.com/adrianliechti/go-cli/termtext"
	"github.com/adrianliechti/go-cli/tui"
)

func TestTwoPaneResponsiveDrillDownAndFilter(t *testing.T) {
	items := []string{"alpha.go", "beta.go"}
	o := newTwoPaneOverlay("changes", "2 files", len(items),
		func(selected bool, index int) string { return items[index] },
		func(index int) []string { return []string{"detail for " + items[index], "second line"} },
		func(index int) string { return items[index] },
	)
	o.Render(60, 12)
	if !o.narrow || o.detailView {
		t.Fatalf("initial narrow state = narrow:%v detail:%v", o.narrow, o.detailView)
	}
	o.HandleKey(tui.KeyEvent{Key: tui.KeyEnter})
	if !o.detailView {
		t.Fatal("enter did not drill into detail")
	}
	if closed := o.HandleKey(tui.KeyEvent{Key: tui.KeyEsc}); closed || o.detailView {
		t.Fatal("first escape did not return to list")
	}

	o.HandleKey(tui.KeyEvent{Key: tui.KeyRune, Rune: '/'})
	o.HandleKey(tui.KeyEvent{Key: tui.KeyRune, Rune: 'b'})
	o.HandleKey(tui.KeyEvent{Key: tui.KeyEnter})
	if o.list.Len() != 1 || o.list.Current() != 1 {
		t.Fatalf("%d matches, item %d", o.list.Len(), o.list.Current())
	}
	for _, line := range o.Render(60, 12) {
		if termtext.Width(line) > 60 {
			t.Fatalf("narrow row overflow: %d", termtext.Width(line))
		}
	}

	o.Render(120, 24)
	if o.narrow {
		t.Fatal("120-column overlay remained narrow")
	}
}

func TestTwoPaneWideEnterAndRowWidth(t *testing.T) {
	items := []string{"alpha.go", "beta.go"}
	o := newTwoPaneOverlay("changes", "2 files", len(items),
		func(selected bool, index int) string { return items[index] },
		func(index int) []string {
			lines := make([]string, 30)
			for i := range lines {
				lines[i] = strings.Repeat("x", 200)
			}
			return lines
		},
		func(index int) string { return items[index] },
	)

	const width = 120
	lines := o.Render(width, 20)
	if o.narrow {
		t.Fatal("120 columns rendered narrow")
	}
	for row := 2; row < len(lines)-1; row++ {
		if got := termtext.Width(lines[row]); got != width {
			t.Fatalf("content row %d width = %d, want %d", row, got, width)
		}
	}

	o.HandleKey(tui.KeyEvent{Key: tui.KeyEnter})
	if !o.focusRight {
		t.Fatal("enter did not focus the detail pane")
	}
}

func TestTwoPaneCtrlCClosesWhileSearching(t *testing.T) {
	o := newTwoPaneOverlay("changes", "1 file", 1,
		func(bool, int) string { return "main.go" },
		func(int) []string { return []string{"diff"} },
		func(int) string { return "main.go" },
	)
	o.HandleKey(tui.KeyEvent{Key: tui.KeyRune, Rune: '/'})
	if !o.searching {
		t.Fatal("search did not open")
	}
	if !o.HandleKey(tui.KeyEvent{Key: tui.KeyCtrl, Rune: 'c'}) {
		t.Fatal("Ctrl+C was swallowed by the overlay search")
	}
}
