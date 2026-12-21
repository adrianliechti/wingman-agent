package browser

import (
	"context"
	"errors"
	"image"
	"strings"

	"github.com/adrianliechti/scout/agent"
	"github.com/adrianliechti/scout/browser"
	"github.com/adrianliechti/wingman-agent/pkg/harness/tool/computer"
)

// ComputerPage gives the computer tool a fresh, fixed-size Scout page. Only
// the address entered by the user grants an origin. There is no native file
// picker, download handler or connection to the system clipboard here.
func ComputerPage(ctx context.Context, raw string) (computer.Surface, error) {
	u, key, err := parseURL(raw)
	if err != nil {
		return nil, err
	}
	s := New(ctx)
	s.allow(key)
	if _, err := s.scout.Navigate(ctx, u.String(), false); err != nil {
		s.Close()
		return nil, err
	}
	return &computerPage{s}, nil
}

// The computer session serializes all access to this tab.
type computerPage struct{ *Session }

func (p *computerPage) View() (computer.View, error) {
	var v computer.View
	err := p.scout.Active().Page.Do(func(c *browser.Context) {
		if c != nil && !c.Disposed() {
			w, h := c.ViewportSize()
			v = computer.View{Target: c.URL().String(), Document: c.LoaderID(), Size: image.Pt(int(w), int(h))}
		}
	})
	if v.Target == "" && err == nil {
		err = errors.New("page no longer available")
	}
	return v, err
}

func (p *computerPage) Screenshot(ctx context.Context) ([]byte, error) {
	data, _, err := p.scout.Screenshot(ctx, agent.ScreenshotOptions{})
	return data, err
}

func (p *computerPage) Input(ctx context.Context, view computer.View, a computer.Action) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if a.Type == "keypress" {
		_, err := p.scout.Press(ctx, strings.Join(a.Keys, "+"))
		return err
	}
	var failure error
	err := p.scout.Active().Page.Do(func(c *browser.Context) {
		if c == nil || c.Disposed() || c.LoaderID() != view.Document || c.URL().String() != view.Target {
			failure = errors.New("page changed before input")
			return
		}
		if ctx.Err() != nil {
			failure = ctx.Err()
			return
		}
		if a.Type == "type" {
			c.InsertText(a.Text)
			return
		}
		mouse := browser.MouseInit{X: float64(a.Point.X), Y: float64(a.Point.Y)}
		for _, key := range a.Keys {
			mouse.Modifiers |= map[string]int{"alt": 1, "ctrl": 2, "cmd": 4, "shift": 8}[key]
		}
		c.MouseEvent("mouseMoved", mouse)
		switch a.Type {
		case "move":
		case "scroll":
			mouse.DeltaX, mouse.DeltaY = float64(a.Scroll.X), float64(a.Scroll.Y)
			c.MouseEvent("mouseWheel", mouse)
		case "click", "double_click", "drag":
			mouse.Button = map[string]int{"left": 0, "wheel": 1, "right": 2, "back": 3, "forward": 4}[a.Button]
			count := 1
			if a.Type == "double_click" {
				count = 2
			}
			for n := 1; n <= count && !c.Disposed(); n++ {
				mouse.ClickCount, mouse.Buttons = n, browser.ButtonBit(mouse.Button)
				c.MouseEvent("mousePressed", mouse)
				if a.Type == "drag" {
					for _, pt := range a.Path[1:] {
						if c.Disposed() || ctx.Err() != nil {
							break
						}
						mouse.X, mouse.Y = float64(pt.X), float64(pt.Y)
						c.MouseEvent("mouseMoved", mouse)
					}
					mouse.ClickCount = 0
				}
				if !c.Disposed() {
					mouse.Buttons = 0
					c.MouseEvent("mouseReleased", mouse)
				}
			}
		default:
			failure = errors.New("unsupported page input")
		}
	})
	return errors.Join(err, failure, ctx.Err())
}
