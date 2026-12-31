package code

import (
	"fmt"
	"slices"
	"strings"

	"github.com/adrianliechti/go-cli/fuzzy"
	"github.com/adrianliechti/go-cli/termtext"
	"github.com/adrianliechti/go-cli/tui"
	"github.com/adrianliechti/wingman-agent/pkg/tui/theme"
)

const popupMaxRows = 8

// One cell of padding on either side of the content, followed by the
// scrollbar in the outermost cell.
func popupRow(text string, width int, selected bool, marker string) string {
	inner := max(0, width-3)
	line := " " + termtext.Pad(termtext.Truncate(text, inner, "…"), inner) + " "
	if selected {
		line = selectionLine(line, max(0, width-1))
	}
	return scrollbarLine(line, width, marker)
}

func popupText(text string, width int) string {
	return termtext.Pad(termtext.Truncate(" "+text, max(0, width-1), "…"), max(0, width-1)) + " "
}

type PopupItem struct {
	ID             string
	Label          string
	Value          string // in a column of its own
	Detail         string
	Group          string
	Keywords       string
	Shortcut       string
	Checked        bool
	Disabled       bool
	DisabledReason string
}

type popupKind int

const (
	popupCommands popupKind = iota
	popupList
	popupPalette
)

// Popup is the list behind slash-command completion, the command center and
// the other pickers. It renders below the composer. Slash commands filter as
// the user types in the editor; the standalone kinds capture all input.
type Popup struct {
	kind   popupKind
	title  string
	header []string

	list   tui.List[PopupItem]
	search *fuzzy.Index

	multi       bool
	acceptEmpty bool
	labelOnly   bool
	selected    map[string]bool
	maxRows     int

	accepted bool

	hotkeys  map[rune]string
	action   string // what Enter does, for the hints
	stay     bool   // onAccept closes the popup itself, when it is done
	onAccept func(ids []string)
	onStep   func(id string, step int) // for the left and right keys
	onCancel func()
	refresh  func() // opens the picker again, for what changed meanwhile
	showsMCP bool   // refreshes when a server connects or fails
	// mouseRows maps rendered rows to rows of the list; headings and padding
	// are deliberately absent.
	mouseRows map[int]int
	closeRow  int
}

func newPopup(kind popupKind, title string, items []PopupItem, onAccept func(ids []string)) *Popup {
	p := &Popup{
		kind:     kind,
		title:    title,
		selected: map[string]bool{},
		onAccept: onAccept,
		maxRows:  popupMaxRows,
	}
	p.list = tui.List[PopupItem]{
		Items:    items,
		Find:     p.find,
		Disabled: func(item PopupItem) bool { return item.Disabled },
	}
	p.list.Search("")
	return p
}

func (p *Popup) standalone() bool { return p.kind != popupCommands }

func (p *Popup) searchText(item PopupItem) string {
	if p.labelOnly {
		return strings.TrimSpace(item.Label + " " + item.Keywords)
	}
	return strings.TrimSpace(item.Label + " " + item.Detail + " " + item.Keywords + " " + item.Group)
}

func (p *Popup) find(query string) []int {
	if p.kind == popupCommands {
		var found []int
		for i, item := range p.list.Items {
			if strings.HasPrefix(item.Label, query) {
				found = append(found, i)
			}
		}
		return found
	}
	// labelOnly is configured after construction, before the first search.
	if p.search == nil {
		p.search = fuzzy.NewFunc(p.list.Items, p.searchText)
	}
	found := p.search.Find(query)
	if p.kind == popupPalette {
		// Search filters the catalog in place, keeping familiar commands in
		// their original order as the query grows. Groups are contiguous.
		slices.Sort(found)
	}
	return found
}

func (p *Popup) SetQuery(query string) {
	if query == p.list.Query {
		return
	}
	previous, row := p.list.Current(), p.list.Row()-p.list.Scroll.Offset
	p.list.Search(query)
	if !p.commandList() {
		return
	}
	best, bestRank := -1, 3
	for i := range p.list.Len() {
		item := p.list.Match(i)
		if p.list.Items[item].Disabled {
			continue
		}
		rank := commandMatchRank(p.list.Items[item].Label, query)
		if rank < bestRank || rank == bestRank && item == previous {
			best, bestRank = item, rank
		}
	}
	if best >= 0 {
		p.list.Select(best)
	}
	if best >= 0 && best == previous {
		p.list.Scroll.Offset = max(p.list.Row()-row, 0)
	}
}

func (p *Popup) SetSelected(id string, on bool) {
	if on {
		p.selected[id] = true
	} else {
		delete(p.selected, id)
	}
}

func (p *Popup) toggleCurrent() {
	if item, ok := p.Current(); ok {
		p.SetSelected(item.ID, !p.selected[item.ID])
	}
}

func (p *Popup) SelectID(id string) {
	p.list.Select(slices.IndexFunc(p.list.Items, func(item PopupItem) bool { return item.ID == id }))
}

func (p *Popup) Current() (PopupItem, bool) {
	if index := p.list.Current(); index >= 0 {
		return p.list.Items[index], true
	}
	return PopupItem{}, false
}

func (p *Popup) accept() bool {
	var ids []string

	if p.multi {
		for _, item := range p.list.Items {
			if p.selected[item.ID] {
				ids = append(ids, item.ID)
			}
		}
		// A selection can include items that the list doesn't offer.
		for id := range p.selected {
			if !slices.Contains(ids, id) {
				ids = append(ids, id)
			}
		}
	} else if item, ok := p.Current(); ok {
		if item.Disabled {
			return false
		}
		ids = []string{item.ID}
	}

	if len(ids) > 0 || p.acceptEmpty {
		p.accepted = !p.stay
		if p.onAccept != nil {
			p.onAccept(ids)
		}
		return !p.stay
	}
	return false
}

func (p *Popup) acceptID(id string) {
	p.accepted = true
	if p.onAccept != nil {
		p.onAccept([]string{id})
	}
}

// HandleKey processes navigation. Returns (consumed, closed).
func (p *Popup) HandleKey(ev tui.KeyEvent) (bool, bool) {
	switch ev.Key {
	case tui.KeyTab:
		if p.multi {
			p.toggleCurrent()
			p.list.Move(1)
			return true, false
		}
		if p.kind == popupCommands {
			return true, p.accept()
		}
		return false, false
	case tui.KeyEnter:
		return true, p.accept()
	case tui.KeyEsc:
		return true, true
	case tui.KeyRune, tui.KeyBackspace, tui.KeyCtrl:
		if !p.standalone() {
			return false, false
		}
	}

	switch {
	case p.onStep != nil && (ev.Key == tui.KeyLeft || ev.Key == tui.KeyRight):
		if item, ok := p.Current(); ok && !item.Disabled {
			p.onStep(item.ID, map[tui.Key]int{tui.KeyLeft: -1, tui.KeyRight: 1}[ev.Key])
		}
	case ev.Key == tui.KeyBackspace:
		p.SetQuery(termtext.TrimLast(p.list.Query))
	case ev.Key == tui.KeyCtrl:
		return true, ev.Rune == 'c'
	case ev.Key == tui.KeyRune && !ev.Alt:
		if id, ok := p.hotkeys[ev.Rune]; ok {
			p.acceptID(id)
			return true, true
		}
		if p.multi && ev.Rune == ' ' {
			p.toggleCurrent()
		} else {
			p.SetQuery(p.list.Query + string(ev.Rune))
		}
	default:
		return p.list.HandleKey(ev) || p.standalone(), false
	}
	return true, false
}

func (p *Popup) Render(width int) []string {
	p.mouseRows = make(map[int]int)
	p.closeRow = -1
	if width <= 0 {
		return nil
	}
	if p.commandList() {
		return p.renderCommands(width)
	}
	t := theme.Default

	var lines []string

	for _, line := range p.header {
		lines = append(lines, popupText(line, width))
	}

	if p.title != "" {
		title := p.title
		if p.kind == popupList && p.list.Query != "" {
			title += "  " + p.list.Query
		}
		p.closeRow = len(lines)
		lines = append(lines, closeHeader(" "+cellIndent+dim(title), width))
	}

	if p.list.Len() == 0 {
		lines = append(lines, popupRow(cellIndent+dim("  no matches"), width, false, " "))
		return lines
	}

	for row, index := range p.list.Visible(p.maxRows) {
		item := p.list.Items[index]
		current := index == p.list.Current()
		marker := "  "
		if p.multi {
			marker = dim("□ ")
			if p.selected[item.ID] {
				marker = colored(t.Cyan, "■ ")
			}
		} else if item.Checked {
			marker = colored(t.Cyan, "✓ ")
		}

		var line string
		if current {
			line = colored(t.Cyan, "› ") + marker + colored(t.Foreground, commandLine(item.Label))
		} else {
			line = "  " + marker + colored(t.Foreground, commandLine(item.Label))
		}

		detail := commandLine(item.Detail)
		if item.Disabled && item.DisabledReason != "" {
			detail = commandLine(item.DisabledReason)
		}
		if detail != "" {
			line += "  " + dim(detail)
		}
		if item.Shortcut != "" {
			line += "  " + dim(commandLine(item.Shortcut))
		}
		if item.Disabled {
			line = dim(termtext.Strip(line))
		}
		p.mouseRows[len(lines)] = p.list.Scroll.Offset + row
		lines = append(lines, popupRow(cellIndent+line, width, current, scrollMarker(row, p.list.Scroll)))
	}

	if p.list.Len() > p.maxRows {
		lines = append(lines, popupText(cellIndent+dim(fmt.Sprintf("  (%d/%d)", p.list.Row()+1, p.list.Len())), width))
	}
	return lines
}
