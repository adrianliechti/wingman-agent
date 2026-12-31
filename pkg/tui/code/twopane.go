package code

import (
	"strconv"
	"strings"

	"github.com/adrianliechti/go-cli/ansi"
	"github.com/adrianliechti/go-cli/termtext"
	"github.com/adrianliechti/go-cli/tui"
	"github.com/adrianliechti/wingman-agent/pkg/tui/theme"
)

const (
	paneListWidth     = 40
	twoPaneBreakpoint = 88
)

// twoPaneOverlay is the shared searchable frame behind /diff.
// Wide terminals show list and detail together; narrow terminals drill from
// the list into a full-width detail view.
type twoPaneOverlay struct {
	title  string
	status string

	item       func(selected bool, index int) string
	content    func(index int) []string
	searchText func(index int) string

	list   tui.List[int]
	detail []string
	scroll tui.Scroll // of the detail

	focusRight bool
	detailView bool
	narrow     bool
	searching  bool
}

func newTwoPaneOverlay(title, status string, count int, item func(selected bool, index int) string, content func(index int) []string, search func(index int) string) *twoPaneOverlay {
	o := &twoPaneOverlay{title: title, status: status, item: item, content: content, searchText: search}
	o.list.Items = make([]int, count)
	o.list.Find = o.find
	o.loadDetail()
	return o
}

func (o *twoPaneOverlay) find(query string) []int {
	query = strings.ToLower(strings.TrimSpace(query))
	var found []int
	for i := range o.list.Items {
		if query == "" || o.searchText != nil && strings.Contains(strings.ToLower(o.searchText(i)), query) {
			found = append(found, i)
		}
	}
	return found
}

func (o *twoPaneOverlay) search(query string) {
	current := o.list.Current()
	o.list.Search(query)
	o.list.Select(current)
	o.loadDetail()
}

func (o *twoPaneOverlay) loadDetail() {
	o.detail = nil
	o.scroll.Offset = 0
	if index := o.list.Current(); index >= 0 && o.content != nil {
		o.detail = o.content(index)
	}
	o.scroll.Resize(o.scroll.Rows, len(o.detail))
}

func (o *twoPaneOverlay) showsDetail() bool { return o.detailView || o.focusRight }

func (o *twoPaneOverlay) handleSearchKey(ev tui.KeyEvent) {
	switch ev.Key {
	case tui.KeyEnter:
		o.searching = false
	case tui.KeyEsc:
		o.searching = false
		o.search("")
	case tui.KeyBackspace:
		o.search(termtext.TrimLast(o.list.Query))
	case tui.KeyRune:
		if !ev.Alt {
			o.search(o.list.Query + string(ev.Rune))
		}
	}
}

func (o *twoPaneOverlay) HandlePaste(text string) bool {
	if !o.searching {
		return false
	}
	o.search(appendPastedSearchQuery(o.list.Query, text))
	return true
}

func (o *twoPaneOverlay) HandleKey(ev tui.KeyEvent) bool {
	if ev.Key == tui.KeyCtrl && ev.Rune == 'c' {
		return true
	}
	if o.searching {
		o.handleSearchKey(ev)
		return false
	}

	switch ev.Key {
	case tui.KeyEsc:
		switch {
		case o.list.Query != "":
			o.search("")
		case o.narrow && o.detailView:
			o.detailView = false
		default:
			return true
		}
		return false
	case tui.KeyTab:
		if o.narrow {
			o.detailView = !o.detailView && o.list.Current() >= 0
		} else {
			o.focusRight = !o.focusRight
		}
		return false
	case tui.KeyRight, tui.KeyEnter:
		if o.narrow {
			o.detailView = o.detailView || o.list.Current() >= 0
		} else {
			o.focusRight = true
		}
		return false
	case tui.KeyLeft:
		o.detailView = false
		o.focusRight = false
		return false
	case tui.KeyRune:
		switch ev.Rune {
		case '/':
			o.searching = true
			o.detailView = false
			o.search("")
			return false
		case 'q':
			return true
		}
	}

	ev = pagingKey(ev)
	if o.showsDetail() {
		o.scroll.HandleKey(ev)
	} else if ev.Key != tui.KeyRune && ev.Key != tui.KeyBackspace {
		o.move(func() { o.list.HandleKey(ev) })
	}
	return false
}

func (o *twoPaneOverlay) move(change func()) {
	previous := o.list.Current()
	change()
	if o.list.Current() != previous {
		o.loadDetail()
	}
}

func (o *twoPaneOverlay) HandleMouse(ev tui.MouseEvent) {
	if o.showsDetail() {
		o.scroll.HandleMouse(ev)
	} else {
		o.move(func() { o.list.HandleMouse(ev) })
	}
}

func (o *twoPaneOverlay) renderHeader(width int, detail bool) []string {
	title := bold(o.title)
	if detail {
		if index := o.list.Current(); index >= 0 && o.searchText != nil {
			label, _, _ := strings.Cut(o.searchText(index), "\n")
			title += dim(" › ") + termtext.Truncate(label, max(10, width/2), "…")
		}
	} else {
		title += "  " + o.status
	}
	if o.searching || o.list.Query != "" {
		title += colored(theme.Default.Cyan, "  /"+o.list.Query)
		if o.list.Query != "" {
			title += dim(" · " + strconv.Itoa(o.list.Len()) + " matches")
		}
	}
	return []string{closeHeader(title, width), ""}
}

func (o *twoPaneOverlay) Render(width, height int) []string {
	o.narrow = width < twoPaneBreakpoint
	rows := max(0, height-3)
	o.scroll.Resize(rows, len(o.detail))

	if o.narrow {
		return o.renderNarrow(width, height, rows)
	}
	return o.renderWide(width, height, rows)
}

func (o *twoPaneOverlay) renderWide(width, height, rows int) []string {
	listWidth := min(paneListWidth, max(28, width*36/100))
	detailWidth := max(10, width-listWidth-3)

	lines := o.renderHeader(width, false)
	for row, left := range o.listLines(listWidth, rows) {
		right := " " + scrollbarLine(o.detailLine(row), detailWidth+1, scrollMarker(row, o.scroll))
		line := left + ansi.Reset + " " + panelLine(right, detailWidth+2)
		lines = append(lines, termtext.Truncate(line, width, "…"))
	}
	hints := "↑↓/jk select · enter/right detail · tab switch · / filter · esc close"
	if o.focusRight {
		hints = "↑↓/jk scroll · g/G top/bottom · tab/left list · / filter · esc close"
	}
	if o.searching {
		hints = "type to filter · enter accept · esc clear"
	}
	lines = append(lines, termtext.Truncate(dim(hints), width, "…"))
	return lines[:min(len(lines), height)]
}

func (o *twoPaneOverlay) renderNarrow(width, height, rows int) []string {
	lines := o.renderHeader(width, o.detailView)
	if !o.detailView {
		lines = append(lines, o.listLines(width, rows)...)
		hints := "↑↓/jk select · enter/right open · / filter · esc close"
		if o.searching {
			hints = "type to filter · enter accept · esc clear"
		}
		lines = append(lines, termtext.Truncate(dim(hints), width, "…"))
		return lines[:min(len(lines), height)]
	}

	for row := range rows {
		lines = append(lines, scrollbarLine(o.detailLine(row), width, scrollMarker(row, o.scroll)))
	}
	lines = append(lines, termtext.Truncate(dim("↑↓/jk scroll · g/G top/bottom · left/esc back"), width, "…"))
	return lines[:min(len(lines), height)]
}

func (o *twoPaneOverlay) listLines(width, rows int) []string {
	lines := make([]string, rows)
	for row, index := range o.list.Visible(rows) {
		selected := index == o.list.Current() && !o.showsDetail()
		lines[row] = o.item(selected, index)
		if selected {
			lines[row] = selectionLine(lines[row], max(0, width-1))
		}
	}
	for row, line := range lines {
		lines[row] = scrollbarLine(line, width, scrollMarker(row, o.list.Scroll))
	}
	return lines
}

func (o *twoPaneOverlay) detailLine(row int) string {
	if index := o.scroll.Offset + row; index < len(o.detail) {
		return o.detail[index]
	}
	return ""
}
