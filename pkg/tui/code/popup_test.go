package code

import (
	"fmt"
	"strings"
	"testing"

	"github.com/adrianliechti/go-cli/termtext"
	"github.com/adrianliechti/go-cli/tui"
)

func TestPopupArrowsKeepSelectionVisibleAndStopAtBoundaries(t *testing.T) {
	items := make([]PopupItem, 30)
	for i := range items {
		items[i] = PopupItem{ID: fmt.Sprint(i), Label: fmt.Sprintf("command %02d", i)}
	}
	for _, kind := range []popupKind{popupCommands, popupPalette} {
		popup := newPopup(kind, "commands", items, nil)
		popup.maxRows = 5
		check := func(want int) {
			t.Helper()
			item, ok := popup.Current()
			if !ok || item.ID != items[want].ID {
				t.Fatalf("selected %+v, want %s", item, items[want].ID)
			}
			if output := termtext.Strip(strings.Join(popup.Render(80), "\n")); !strings.Contains(output, "›   "+items[want].Label) {
				t.Fatalf("selected command was not visible: %s", output)
			}
		}
		popup.HandleKey(tui.KeyEvent{Key: tui.KeyUp})
		check(0)
		for i := 1; i < len(items); i++ {
			popup.HandleKey(tui.KeyEvent{Key: tui.KeyDown})
			check(i)
		}
		popup.HandleKey(tui.KeyEvent{Key: tui.KeyDown})
		check(len(items) - 1)
		for i := len(items) - 2; i >= 0; i-- {
			popup.HandleKey(tui.KeyEvent{Key: tui.KeyUp})
			check(i)
		}
	}
}

func TestPopupRecoversAfterEmptySearchAndCanAcceptEmptyMulti(t *testing.T) {
	p := newPopup(popupPalette, "commands", []PopupItem{{ID: "one", Label: "one"}}, nil)
	p.SetQuery("missing")
	p.HandleKey(tui.KeyEvent{Key: tui.KeyPgDn})
	p.SetQuery("")
	if item, ok := p.Current(); !ok || item.ID != "one" {
		t.Fatalf("popup did not recover current item: %+v, %v", item, ok)
	}

	accepted := false
	p = newPopup(popupList, "context", []PopupItem{{ID: "one", Label: "one"}}, func(ids []string) {
		accepted = len(ids) == 0
	})
	p.multi = true
	p.acceptEmpty = true
	_, closed := p.HandleKey(tui.KeyEvent{Key: tui.KeyEnter})
	if !closed || !accepted {
		t.Fatal("empty multi-selection was not applied")
	}
}

func TestPaletteFilterKeepsGroupsContiguousWithoutAddingHeadingRows(t *testing.T) {
	items := []PopupItem{
		{ID: "a", Label: "/diff", Detail: "Show changes from baseline", Group: "Workspace", Keywords: "diff"},
		{ID: "b", Label: "/problems", Detail: "Show problems", Group: "Workspace", Keywords: "problems"},
		{ID: "g", Label: "Open transcript", Detail: "Search and inspect the complete session", Group: "Workspace", Keywords: "history tools reasoning activity"},
		{ID: "c", Label: "/resume", Detail: "Resume a previous session", Group: "Session", Keywords: "resume"},
		{ID: "d", Label: "/clear", Detail: "Clear chat history", Group: "Session", Keywords: "clear"},
		{ID: "e", Label: "/model", Detail: "Select AI model", Group: "Agent", Keywords: "model"},
		{ID: "f", Label: "/effort", Detail: "Set reasoning effort", Group: "Agent", Keywords: "effort"},
		{ID: "h", Label: "/quit", Detail: "Exit application", Group: "Application", Keywords: "quit"},
	}

	p := newPopup(popupPalette, "commands", items, nil)
	p.maxRows = 20
	p.SetQuery("e")

	seen := map[string]bool{}
	last := ""
	for row := range p.list.Len() {
		idx := p.list.Match(row)
		group := p.list.Items[idx].Group
		if group != last && seen[group] {
			t.Fatalf("group %q split across the filtered list", group)
		}
		seen[group] = true
		last = group
	}

	lines := p.Render(120)
	if len(lines) != len(items)+3 { // breadcrumb, space and border
		t.Fatalf("group headers changed the viewport height: %q", lines)
	}
	if footer := termtext.Strip(lines[len(lines)-1]); !strings.Contains(footer, p.list.Items[p.list.Current()].Group) {
		t.Fatalf("selected category missing from footer: %q", footer)
	}
}

func TestCommandListKeepsGeometryAcrossFilteringAndScrolling(t *testing.T) {
	items := make([]PopupItem, 20)
	for i := range items {
		items[i] = PopupItem{ID: fmt.Sprint(i), Label: fmt.Sprintf("/command-%02d", i), Detail: "A description", Group: fmt.Sprintf("group %d", i/3)}
	}
	for _, kind := range []popupKind{popupCommands, popupPalette} {
		p := newPopup(kind, "commands", items, nil)
		p.maxRows = 5
		height := len(p.Render(80))
		for _, query := range []string{"/command", "/command-01", "/missing", "", "/command-1"} {
			p.SetQuery(query)
			for _, width := range []int{8, 30, 80, 120} {
				lines := p.Render(width)
				if len(lines) != height {
					t.Fatalf("kind %d query %q moved the composer: %d rows, want %d", kind, query, len(lines), height)
				}
				for _, line := range lines {
					if termtext.Width(line) > width {
						t.Fatalf("command row overflowed width %d: %q", width, line)
					}
				}
			}
		}
		p.SetQuery("")
		for range len(items) {
			p.HandleKey(tui.KeyEvent{Key: tui.KeyDown})
			if len(p.Render(80)) != height {
				t.Fatal("crossing a group boundary moved the composer")
			}
		}
	}
}

func TestCommandSearchPreservesSelectionAndColumnPositions(t *testing.T) {
	p := newPopup(popupPalette, "commands", []PopupItem{
		{ID: "one", Label: "/alpha", Detail: "first description", Group: "Workspace"},
		{ID: "two", Label: "/alphabet-long", Detail: "second description", Group: "Workspace", Checked: true, Shortcut: "ctrl+a"},
		{ID: "three", Label: "/beta", Detail: "third description", Group: "Agent"},
	}, nil)
	p.SelectID("two")
	before := p.Render(100)
	p.SetQuery("alphabet")
	after := p.Render(100)
	if item, ok := p.Current(); !ok || item.ID != "two" {
		t.Fatalf("search changed the selected command: %+v", item)
	}
	if !strings.Contains(termtext.Strip(after[0]), "alphabet") {
		t.Fatalf("search query was not visible: %q", after[0])
	}
	var labelColumn, detailColumn, shortcutColumn int
	for _, lines := range [][]string{before, after} {
		for _, line := range lines {
			plain := termtext.Strip(line)
			if !strings.Contains(plain, "/alphabet-long") {
				continue
			}
			label, detail, shortcut := strings.Index(plain, "/alphabet-long"), strings.Index(plain, "second description"), strings.Index(plain, "ctrl+a")
			if labelColumn != 0 && (label != labelColumn || detail != detailColumn || shortcut != shortcutColumn) {
				t.Fatalf("search moved columns: %q", plain)
			}
			labelColumn, detailColumn, shortcutColumn = label, detail, shortcut
		}
	}
	if labelColumn < 0 || detailColumn <= labelColumn || shortcutColumn <= detailColumn {
		t.Fatal("command columns were not rendered")
	}
}

func TestCommandSearchKeepsScrollPositionWhenQueryIsUnchanged(t *testing.T) {
	items := make([]PopupItem, 12)
	for i := range items {
		items[i] = PopupItem{ID: fmt.Sprint(i), Label: fmt.Sprintf("/command-%d", i)}
	}
	p := newPopup(popupCommands, "", items, nil)
	p.maxRows = 4
	p.SelectID("7")
	before := strings.Join(p.Render(80), "\n")
	p.SetQuery(p.list.Query)
	if after := strings.Join(p.Render(80), "\n"); after != before {
		t.Fatal("unchanged command query reset the scroll position")
	}
}

func TestCommandSearchSelectsNameMatchesBeforeDescriptionMatches(t *testing.T) {
	p := newPopup(popupPalette, "commands", []PopupItem{
		{ID: "context", Label: "Manage context", Detail: "Attach or remove images and workspace files", Group: "Workspace"},
		{ID: "model", Label: "/model", Detail: "Select AI model and effort", Group: "Agent"},
		{ID: "models", Label: "/model-tools", Detail: "Other model commands", Group: "Agent"},
	}, nil)
	for _, query := range []string{"m", "mo", "mod", "model"} {
		p.SetQuery(query)
	}
	if item, _ := p.Current(); item.ID != "model" {
		t.Fatalf("model search selected a description match: %+v", item)
	}
	p.SetQuery("mo")
	p.SelectID("models")
	p.SetQuery("mod")
	if item, _ := p.Current(); item.ID != "models" {
		t.Fatalf("search reset a matching manual selection: %+v", item)
	}
	p.SetQuery("model")
	if item, _ := p.Current(); item.ID != "model" {
		t.Fatalf("exact command did not take precedence: %+v", item)
	}
}

func TestQueryChangeResetsSelectionToFirstEnabled(t *testing.T) {
	p := newPopup(popupPalette, "commands", []PopupItem{
		{ID: "1", Label: "/model"},
		{ID: "2", Label: "/mode-x"},
		{ID: "3", Label: "/effort"},
		{ID: "4", Label: "/memory"},
	}, nil)
	p.HandleKey(tui.KeyEvent{Key: tui.KeyDown})
	p.HandleKey(tui.KeyEvent{Key: tui.KeyDown})

	p.SetQuery("m")
	if p.list.Row() != 0 {
		t.Fatalf("index = %d after query change, want 0", p.list.Row())
	}

	p = newPopup(popupPalette, "commands", []PopupItem{
		{ID: "x", Label: "/plan", Disabled: true},
		{ID: "y", Label: "/plans"},
	}, nil)
	p.SetQuery("plan")
	if item, ok := p.Current(); !ok || item.Disabled {
		t.Fatalf("selection landed on a disabled item: %+v, %v", item, ok)
	}
}

func TestLabelOnlySearchIgnoresDetail(t *testing.T) {
	p := newPopup(popupList, "context", []PopupItem{
		{ID: "file:main.go", Label: "main.go", Detail: "workspace file"},
		{ID: "file:readme.md", Label: "readme.md", Detail: "workspace file"},
	}, nil)
	p.labelOnly = true

	p.SetQuery("file")
	if p.list.Len() != 0 {
		t.Fatalf("detail text matched: %d items", p.list.Len())
	}

	p.SetQuery("main")
	if item, ok := p.Current(); !ok || item.ID != "file:main.go" {
		t.Fatalf("label match = %+v, %v", item, ok)
	}
}

func TestPopupSearchRanksLabelsAndInitials(t *testing.T) {
	p := newPopup(popupList, "actions", []PopupItem{
		{ID: "gap", Label: "Magic"},
		{ID: "initials", Label: "Go CLI"},
		{ID: "prefix", Label: "GC settings", Keywords: "memory"},
		{ID: "exact", Label: "\x1b[32mGC\x1b[0m"},
	}, nil)
	for _, tc := range []struct{ query, id string }{
		{"gc", "exact"}, {"memory", "prefix"}, {"gcl", "initials"}, {"gc", "exact"},
	} {
		p.SetQuery(tc.query)
		if item, ok := p.Current(); !ok || item.ID != tc.id {
			t.Errorf("query %q selected %+v, want %s", tc.query, item, tc.id)
		}
	}
}
