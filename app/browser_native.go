// Adapted from Scout app/desktop/native.go (MIT, Adrian Liechti).
package main

import (
	"cmp"
	"image"
	"math"
	"slices"
	"sync"

	"github.com/adrianliechti/go-shell"
	"github.com/adrianliechti/scout/browser"
)

// The view and socket reader share the surface. Images are borrowed from
// Scout for just one Present. Only their geometry and shell IDs live here.
type drawingSurface interface {
	Present(image.Rectangle, []shell.Layer) error
	Close()
}

type nativePage struct {
	mu           sync.Mutex
	surface      drawingSurface
	err          error
	bounds       image.Rectangle
	ratio, scale float64
	x, y         float64
	nextID       uint64
	layers       []browser.CompositorLayer
	tiles        map[browser.TileRef]*nativeTile
	ordered      map[int][]*nativeTile
	// video returns a player's video (the tab's mediaHost), videoIDs the
	// shell layer of each video layer.
	video    func(player int) *shell.Video
	videoIDs map[int]uint64
}

type nativeTile struct {
	id      uint64
	x, y    float64 // CSS pixels in the document, or the viewport for fixed content
	size    image.Point
	updates []*image.RGBA
}

func (n *nativePage) Close() {
	n.mu.Lock()
	defer n.mu.Unlock()
	if n.surface != nil {
		n.surface.Close()
		n.surface = nil
		n.layers, n.tiles, n.ordered, n.videoIDs = nil, nil, nil, nil
	}
}

func (n *nativePage) SetBounds(bounds image.Rectangle, ratio float64) {
	n.mu.Lock()
	defer n.mu.Unlock()
	if n.surface == nil || n.err != nil || n.bounds == bounds && n.ratio == ratio {
		return
	}
	n.bounds = bounds
	if ratio > 0 {
		n.ratio = ratio
	}
	if n.scale != 0 {
		n.err = n.present()
	}
}

func (n *nativePage) pixel(css float64) int {
	return int(math.Round(css * n.ratio))
}

// Scroll-only frames move the retained layers without uploading pixels.
func (n *nativePage) Present(f browser.CompositorFrame) error {
	n.mu.Lock()
	defer n.mu.Unlock()
	if n.surface == nil {
		return shell.ErrSurfaceClosed
	}
	if n.err != nil {
		return n.err
	}
	if f.Deferred || !f.Changed() && f.ScrollX == n.x && f.ScrollY == n.y {
		return nil
	}
	n.scale, n.x, n.y = f.Scale, f.ScrollX, f.ScrollY
	n.apply(f)
	n.err = n.present()
	return n.err
}

func (n *nativePage) apply(f browser.CompositorFrame) {
	if f.Reset || n.tiles == nil {
		n.tiles = make(map[browser.TileRef]*nativeTile)
		n.layers = nil
		n.ordered = nil
		n.videoIDs = nil
	}
	if f.LayersChanged || len(f.Drops) > 0 {
		n.ordered = nil
	}
	if f.LayersChanged {
		n.layers = slices.Clone(f.Layers)
		keep := make(map[int]bool, len(n.layers))
		for _, l := range n.layers {
			keep[l.ID] = true
		}
		for ref := range n.tiles {
			if !keep[ref.Layer] {
				delete(n.tiles, ref)
			}
		}
	}
	for _, r := range f.Drops {
		delete(n.tiles, r)
	}
	for _, t := range f.Tiles {
		tile := n.tiles[t.TileRef]
		if tile == nil {
			n.ordered = nil
			n.nextID++
			tile = &nativeTile{id: n.nextID, x: float64(t.X*f.TileSize) / f.Scale, y: float64(t.Y*f.TileSize) / f.Scale}
			n.tiles[t.TileRef] = tile
		}
		tile.size = t.Size
		tile.updates = append(tile.updates, t.Image)
	}
	for _, c := range f.Contents {
		ref := browser.TileRef{Layer: c.Layer}
		if c.Image == nil {
			n.ordered = nil
			delete(n.tiles, ref)
			continue
		}
		tile := n.tiles[ref]
		if tile == nil {
			n.ordered = nil
			n.nextID++
			tile = &nativeTile{id: n.nextID}
			n.tiles[ref] = tile
		}
		tile.x, tile.y = c.X, c.Y
		tile.size = c.Image.Rect.Size()
		tile.updates = []*image.RGBA{c.Image}
	}
}

func (n *nativePage) present() error {
	// Keep visual order stable on scroll. Regroup only when membership changes.
	if n.ordered == nil {
		n.ordered = make(map[int][]*nativeTile)
		for ref, t := range n.tiles {
			n.ordered[ref.Layer] = append(n.ordered[ref.Layer], t)
		}
		for _, tiles := range n.ordered {
			slices.SortFunc(tiles, func(a, b *nativeTile) int { return cmp.Compare(a.id, b.id) })
		}
	}
	order := make([]shell.Layer, 0, len(n.tiles))
	for _, l := range n.layers {
		if l.Kind == browser.VideoLayer {
			if v, ok := n.videoLayer(l); ok {
				order = append(order, v)
			}
			continue
		}
		dx, dy := -n.x, -n.y
		switch l.Kind {
		case browser.FixedLayer:
			dx, dy = 0, 0
		case browser.StickyLayer:
			x, y := l.Sticky.Offset(n.x, n.y)
			dx += x
			dy += y
		}
		// Round shared edges together at fractional DPI.
		for _, t := range n.ordered[l.ID] {
			x, y := t.x+dx, t.y+dy
			left, top := n.pixel(x), n.pixel(y)
			right, bottom := n.pixel(x+float64(t.size.X)/n.scale), n.pixel(y+float64(t.size.Y)/n.scale)
			r := image.Rect(left, top, max(left+1, right), max(top+1, bottom))
			order = append(order, shell.Layer{ID: t.id, Size: t.size, Bounds: r, Updates: t.updates})
			t.updates = nil
		}
	}
	return n.surface.Present(n.bounds, order)
}

// videoLayer is the shell layer showing a video layer's frames: its
// content box, scrolled as the video moves, while the video shows them
// (else its poster, painted below, shows).
func (n *nativePage) videoLayer(l browser.CompositorLayer) (shell.Layer, bool) {
	p := l.Video
	if !p.Show || n.video == nil || p.Rect.W <= 0 || p.Rect.H <= 0 {
		return shell.Layer{}, false
	}
	v := n.video(p.Player)
	if v == nil {
		return shell.Layer{}, false
	}
	dx, dy := -n.x, -n.y
	if p.Fixed {
		dx, dy = 0, 0
	}
	if p.Stuck {
		x, y := l.Sticky.Offset(n.x, n.y)
		dx += x
		dy += y
	}
	x, y := p.Rect.X+dx, p.Rect.Y+dy
	r := image.Rect(n.pixel(x), n.pixel(y), n.pixel(x+p.Rect.W), n.pixel(y+p.Rect.H))
	if r.Empty() {
		return shell.Layer{}, false
	}
	if n.videoIDs == nil {
		n.videoIDs = map[int]uint64{}
	}
	id, ok := n.videoIDs[l.ID]
	if !ok {
		n.nextID++
		id = n.nextID
		n.videoIDs[l.ID] = id
	}
	return shell.Layer{ID: id, Bounds: r, Video: v, Fit: videoFit(p.Fit)}, true
}
