package server

import (
	"bytes"
	"context"
	"errors"
	"io"
	"math"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/adrianliechti/go-extract"
	"github.com/adrianliechti/scout/browser"
	"github.com/adrianliechti/scout/html"
	"github.com/adrianliechti/scout/layout"
	"github.com/adrianliechti/wingman-agent/server/ahp"
	"github.com/coder/websocket"
	"github.com/coder/websocket/wsjson"
)

const (
	maxPreviewDocument = 128 << 20
	maxSessionPreview  = 8 << 20
	documentTileSize   = 1280
)

// An open document belongs to the file tab, never to the chat browser. The
// connection owns Scout's temporary backing file and its lazy page cache.
// Only coordinates go in and pixels and selectable text come back.
func (s *Server) handleDocument(w http.ResponseWriter, r *http.Request) {
	if !ahp.OriginAllowed(r) {
		http.Error(w, "origin not allowed", http.StatusForbidden)
		return
	}
	q := r.URL.Query()
	name := q.Get("path")
	var source io.Reader
	if !q.Has("upload") {
		file, info := s.openPreviewFile(w, name)
		if file == nil {
			return
		}
		defer file.Close()
		if info.Size() > maxPreviewDocument {
			http.Error(w, "Document previews are limited to 128 MB.", http.StatusRequestEntityTooLarge)
			return
		}
		source = io.NewSectionReader(file, 0, info.Size())
	}
	conn, err := websocket.Accept(w, r, &websocket.AcceptOptions{InsecureSkipVerify: true})
	if err != nil {
		return
	}
	defer conn.CloseNow()
	ctx, cancel := context.WithCancel(r.Context())
	defer cancel()
	stop := context.AfterFunc(s.Project.ctx, cancel)
	defer stop()
	if source == nil {
		// A session directory is an AHP resource, not a path on this host.
		// Only the bytes the client already has may be used for the preview.
		conn.SetReadLimit(maxSessionPreview)
		read, done := context.WithTimeout(ctx, 15*time.Second)
		kind, data, err := conn.Read(read)
		done()
		if err != nil || kind != websocket.MessageBinary {
			return
		}
		source = bytes.NewReader(data)
	}
	conn.SetReadLimit(1024)
	requests := make(chan tileRequest, 4)
	go func() {
		defer cancel()
		for {
			var request tileRequest
			if wsjson.Read(ctx, conn, &request) != nil {
				return
			}
			select {
			case requests <- request:
			case <-ctx.Done():
				return
			}
		}
	}()

	b := browser.New(browser.Options{
		ViewportWidth: 1600, ViewportHeight: 720,
		Hooks: browser.Hooks{Request: func(browser.RequestInfo) error { return browser.ErrBlocked }},
	})
	defer b.Close()
	doc := documentView{page: b.NewPage()}
	send := func(value any) error {
		write, done := context.WithTimeout(ctx, 30*time.Second)
		defer done()
		return wsjson.Write(write, conn, value)
	}
	if err := doc.open(ctx, name, source); err != nil {
		_ = send(map[string]string{"error": err.Error()})
		return
	}
	if send(doc) != nil {
		return
	}
	for {
		select {
		case <-ctx.Done():
			return
		case request := <-requests:
			tile, err := doc.render(ctx, request)
			if err != nil {
				_ = send(map[string]string{"error": err.Error()})
				return
			}
			if send(tile) != nil {
				return
			}
		}
	}
}

type documentView struct {
	page     *browser.Page
	nodes    []*html.Node
	Pages    []documentSize `json:"pages"`
	Sheets   []string       `json:"sheets,omitempty"`
	TileSize int            `json:"tileSize"`
}

type documentSize struct {
	Width  int `json:"width"`
	Height int `json:"height"`
}

type tileRequest struct {
	Page int `json:"page"`
	X    int `json:"x"`
	Y    int `json:"y"`
}

type documentTile struct {
	tileRequest
	documentSize
	Image []byte         `json:"image"`
	Text  []documentText `json:"text,omitempty"`
}

type documentText struct {
	X     float64 `json:"x"`
	Y     float64 `json:"y"`
	W     float64 `json:"w"`
	H     float64 `json:"h"`
	Value string  `json:"value"`
}

func (d *documentView) open(ctx context.Context, name string, input io.Reader) error {
	read, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	// A PDF detected by its media type may have no extension. Neither entry
	// point interprets arbitrary input as an HTML file or as a URL.
	set := d.page.SetPDFReader
	if browser.IsDocumentFile(name) && !strings.EqualFold(filepath.Ext(name), ".pdf") {
		set = d.page.SetOfficeReader
	}
	if err := set(read, input); err != nil {
		return errors.New("Could not load the document.")
	}
	var message string
	d.TileSize = documentTileSize
	err := d.page.Do(func(c *browser.Context) {
		// Document() forces all pages to load. The layout already contains a
		// sized placeholder for every page, including the pages of Word text.
		tree := c.LayoutTree()
		if tree == nil || tree.Root == nil {
			return
		}
		root := tree.Root.Node
		d.nodes, _ = c.QuerySelectorAll(root, "[data-page]")
		if len(d.nodes) == 0 {
			if main, _ := c.QuerySelector(root, "main"); main != nil {
				message = c.InnerText(main)
			}
			return
		}
		if nav, _ := c.QuerySelector(root, "nav"); nav != nil {
			// Wingman keeps the sheet tabs outside the scrolling image.
			links, _ := c.QuerySelectorAll(nav, "a")
			for _, link := range links {
				d.Sheets = append(d.Sheets, c.InnerText(link))
			}
			_ = c.RemoveNode(nav)
			tree = c.LayoutTree()
		} else if table, _ := c.QuerySelector(root, "section[data-page] table"); table != nil {
			d.Sheets = []string{"Sheet 1"}
		}
		for _, n := range d.nodes {
			d.Pages = append(d.Pages, pageSize(tree.BoundingRect(n)))
		}
	})
	if message != "" {
		return errors.New(message)
	}
	if err != nil || len(d.Pages) == 0 {
		return errors.New("No pages to display.")
	}
	return nil
}

func pageSize(rect layout.Rect) documentSize {
	return documentSize{Width: max(1, int(math.Ceil(rect.W))), Height: max(1, int(math.Ceil(rect.H)))}
}

func (d *documentView) render(ctx context.Context, request tileRequest) (documentTile, error) {
	tile := documentTile{tileRequest: request}
	if request.Page < 0 || request.Page >= len(d.nodes) || request.X < 0 || request.Y < 0 {
		return tile, errors.New("Invalid document page.")
	}
	var clip layout.Rect
	err := d.page.Do(func(c *browser.Context) {
		n := d.nodes[request.Page]
		// Bring the page into Scout's loading window before measuring it.
		// A workbook only knows a sheet's height once the sheet has loaded.
		c.ScrollIntoView(n)
		tree := c.LayoutTree()
		rect := tree.BoundingRect(n)
		tile.documentSize = pageSize(rect)
		if request.X >= tile.Width || request.Y >= tile.Height {
			return
		}
		clip = layout.Rect{X: rect.X + float64(request.X), Y: rect.Y + float64(request.Y),
			W: float64(min(documentTileSize, tile.Width-request.X)), H: float64(min(documentTileSize, tile.Height-request.Y))}
		// Word flows text across sibling page boxes. Use the rendered line
		// fragments, not the textContent of the paper behind them.
		tree.Root.Walk(func(b *layout.Box) bool {
			if len(tile.Text) >= 10_000 {
				return false
			}
			if !b.IsText() || len(b.Frags) == 0 {
				return true
			}
			xf := b.Xform()
			for _, f := range b.Frags {
				r := xf.Rect(f.Rect)
				if f.Text != "" && !r.Empty() && clip.Contains(r.X, r.Y) {
					tile.Text = append(tile.Text, documentText{r.X - clip.X, r.Y - clip.Y, r.W, r.H, f.Text})
				}
			}
			return true
		})
	})
	if err != nil || clip.Empty() {
		return tile, errors.New("Unable to display this page.")
	}
	tile.Image, err = d.page.Screenshot(ctx, browser.ScreenshotOptions{
		Clip: &browser.Rect{X: clip.X, Y: clip.Y, Width: clip.W, Height: clip.H}, Scale: 1.5,
	})
	return tile, err
}

// Text previews for formats outside Scout's viewer use the same extractor
// as read. Never render the extracted Markdown as active content here.
func (s *Server) handleExtractPreview(w http.ResponseWriter, r *http.Request) {
	name := r.URL.Query().Get("path")
	switch strings.ToLower(filepath.Ext(name)) {
	case ".odt", ".ods", ".odp", ".rtf", ".epub", ".eml", ".msg":
	default:
		http.Error(w, "Unsupported document type.", http.StatusBadRequest)
		return
	}
	data, ok := s.previewBytes(w, r, name)
	if !ok {
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 15*time.Second)
	defer cancel()
	doc, err := extract.Extract(ctx, extract.Input{Name: filepath.Base(name), Data: data}, extract.Options{
		DisableRecursion: true, DiscardAttachmentData: true,
	})
	if err != nil || doc == nil || strings.TrimSpace(doc.Markdown) == "" {
		http.Error(w, "Could not extract text from this document.", http.StatusUnprocessableEntity)
		return
	}
	const maxText = 2 << 20
	writeJSON(w, map[string]any{"text": doc.Markdown[:min(len(doc.Markdown), maxText)], "truncated": len(doc.Markdown) > maxText})
}

func (s *Server) previewBytes(w http.ResponseWriter, r *http.Request, name string) ([]byte, bool) {
	var reader io.Reader = http.MaxBytesReader(w, r.Body, maxSessionPreview)
	if r.Method != http.MethodPost {
		file, info := s.openPreviewFile(w, name)
		if file == nil {
			return nil, false
		}
		defer file.Close()
		if info.Size() > resourceLimit {
			http.Error(w, "Text previews are limited to 16 MB.", http.StatusRequestEntityTooLarge)
			return nil, false
		}
		reader = io.NewSectionReader(file, 0, info.Size())
	}
	data, err := io.ReadAll(reader)
	if err != nil {
		http.Error(w, "Could not read the document.", http.StatusBadRequest)
		return nil, false
	}
	return data, true
}

func (s *Server) openPreviewFile(w http.ResponseWriter, name string) (*os.File, os.FileInfo) {
	w.Header().Set("Cache-Control", "no-store")
	rel, ok := s.resolveExistingRegularFile(w, name)
	if !ok {
		return nil, nil
	}
	f, err := s.Project.workspace.Root.Open(rel)
	if err != nil {
		http.Error(w, "file not found", http.StatusNotFound)
		return nil, nil
	}
	info, err := f.Stat()
	if err != nil || !info.Mode().IsRegular() {
		f.Close()
		http.Error(w, "not a regular file", http.StatusBadRequest)
		return nil, nil
	}
	return f, info
}
