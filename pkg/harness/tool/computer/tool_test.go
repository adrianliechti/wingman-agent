package computer

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"image"
	"image/png"
	"reflect"
	"slices"
	"strings"
	"testing"
	"testing/synctest"

	"github.com/adrianliechti/wingman-agent/pkg/harness/hook"
	"github.com/adrianliechti/wingman-agent/pkg/harness/tool"
)

type fakeSurface struct {
	view       View
	inputs     []Action
	closed     bool
	afterInput func()
}

func (f *fakeSurface) View() (View, error) { return f.view, nil }
func (f *fakeSurface) Close()              { f.closed = true }
func (f *fakeSurface) Screenshot(ctx context.Context) ([]byte, error) {
	var buf bytes.Buffer
	if err := png.Encode(&buf, image.NewRGBA(image.Rect(0, 0, 200, 100))); err != nil {
		return nil, err
	}
	return buf.Bytes(), ctx.Err()
}
func (f *fakeSurface) Input(ctx context.Context, v View, a Action) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	f.inputs = append(f.inputs, a)
	if f.afterInput != nil {
		f.afterInput()
	}
	return nil
}
func newSurface() *fakeSurface {
	return &fakeSurface{view: View{Target: "Shared window", Size: image.Pt(100, 50)}}
}
func batch(actions string) map[string]any {
	var values []any
	if err := json.Unmarshal([]byte("["+actions+"]"), &values); err != nil {
		panic(err)
	}
	return map[string]any{"actions": values}
}

const screenshot = `{"type":"screenshot"}`
const click = `{"type":"click","button":"left","x":100,"y":20}`

func TestComputerBatch(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		f := newSurface()
		var reports []Update
		var reviews []Update
		s := New(t.Context(), f, func(u Update) { reports = append(reports, u) })
		defer s.Close()
		control := s.Tool(Options{Approve: func(_ context.Context, msg Update) (bool, error) {
			reviews = append(reviews, msg)
			return true, nil
		}})
		if !control.NativeComputer || !control.Interactive || control.Effect(nil) != tool.EffectDynamic || control.Effect(batch(screenshot)) != tool.EffectReadOnly || control.Effect(batch(click)) != tool.EffectMutates {
			t.Fatal("incorrect tool declaration or effects")
		}
		if _, err := s.Preview(); err != nil {
			t.Fatal(err)
		}
		if _, err := control.Execute(t.Context(), batch(click)); err == nil || len(reviews) != 0 {
			t.Fatal("a user preview authorized model input")
		}
		result, err := control.Execute(t.Context(), batch(screenshot))
		if err != nil || len(result.Content) != 1 || result.Content[0].Image == nil || len(reviews) != 0 {
			t.Fatalf("capture failed: %v", err)
		}
		actions := batch(click + `,{"type":"type","text":"private🤫"},{"type":"keypress","keys":["CTRL","A"]},{"type":"move","x":8,"y":9},{"type":"drag","path":[{"x":2,"y":4},{"x":12,"y":16}]},{"type":"double_click","x":4,"y":5},{"type":"scroll","x":50,"y":30,"scroll_x":0,"scroll_y":30},{"type":"wait"}`)
		ctx := hook.WithToolCall(t.Context(), tool.ToolCall{ID: "call_1"})
		result, err = control.Execute(ctx, actions)
		if err != nil {
			t.Fatal(err)
		}
		if len(reviews) != 1 || !strings.Contains(reviews[0].Steps[1].Label, "private🤫") || reviews[0].Target != f.view.Target || reviews[0].Steps[0].Points[0] != [2]float64{0.5, 0.2} {
			t.Fatal("review must identify target and exact input")
		}
		if len(f.inputs) != 7 || f.inputs[0].Point != image.Pt(50, 10) || f.inputs[1].Text != "private🤫" || !slices.Equal(f.inputs[2].Keys, []string{"ctrl", "a"}) || !slices.Equal(f.inputs[4].Path, []image.Point{{1, 2}, {6, 8}}) || f.inputs[6].Scroll.Y != 30 {
			t.Fatalf("actions: %#v", f.inputs)
		}
		var labels []string
		done := reports[len(reports)-1]
		for _, step := range done.Steps {
			labels = append(labels, step.Label)
		}
		want := []string{"Click", "Type 8 characters", "Press", "Move pointer", "Drag", "Double-click", "Scroll down", "Wait"}
		if done.Status != "done" || done.ID != "call_1" || done.Index != len(want) || len(done.Image) == 0 || !slices.Equal(labels, want) {
			t.Fatalf("bad activity: %+v", done.Call)
		}
		if !slices.Equal(done.Steps[2].Keys, []string{"ctrl", "a"}) || !slices.Equal(done.Steps[4].Points, [][2]float64{{0.01, 0.04}, {0.06, 0.16}}) {
			t.Fatalf("steps: %+v", done.Steps)
		}
		// The history of a reloaded session comes from the stored result.
		stored, err := json.Marshal(result.Metadata)
		if err != nil || strings.Contains(string(stored), "private") {
			t.Fatalf("stored call: %s %v", stored, err)
		}
		var metadata map[string]any
		if err := json.Unmarshal(stored, &metadata); err != nil {
			t.Fatal(err)
		}
		saved, ok := SavedCall(metadata)
		saved.Time = done.Time
		if !ok || !reflect.DeepEqual(saved, done.Call) {
			t.Fatalf("saved %+v, reported %+v", saved, done.Call)
		}
		for _, u := range reports {
			if data, _ := json.Marshal(u); strings.Contains(string(data), "private") {
				t.Fatal("activity disclosed text")
			}
		}
	})
}

func TestComputerRecordsFailedCall(t *testing.T) {
	f := newSurface()
	var last Update
	s := New(t.Context(), f, func(u Update) { last = u })
	defer s.Close()
	control := s.Tool(Options{Approve: func(context.Context, Update) (bool, error) { return true, nil }})
	if _, err := control.Execute(t.Context(), batch(screenshot)); err != nil {
		t.Fatal(err)
	}
	f.afterInput = func() { f.view.Document = "changed" }
	result, err := control.Execute(t.Context(), batch(click+","+click))
	call, ok := SavedCall(result.Metadata)
	if err == nil || !ok || call.Index != 1 || len(call.Steps) != 2 || call.Error != err.Error() || call.Target != "Shared window" {
		t.Fatalf("recorded %+v for %v", call, err)
	}
	if last.Status != "failed" || !reflect.DeepEqual(last.Call, call) {
		t.Fatalf("reported %+v", last)
	}
	ctx, cancel := context.WithCancel(t.Context())
	f.afterInput = cancel
	if _, err := control.Execute(ctx, batch(screenshot)); err != nil {
		t.Fatal(err)
	}
	result, _ = control.Execute(ctx, batch(click+","+click))
	if call, _ := SavedCall(result.Metadata); call.Error != "Stopped" || call.Index != 0 {
		t.Fatalf("cancelled call: %+v", call)
	}
}

func TestComputerKeyAliases(t *testing.T) {
	actions, err := parse(batch(`{"type":"keypress","keys":["ESC"]},{"type":"keypress","keys":["CMD","RETURN"]}`), image.Pt(200, 100))
	if err != nil || !slices.Equal(actions[0].Keys, []string{"escape"}) || !slices.Equal(actions[1].Keys, []string{"cmd", "enter"}) {
		t.Fatalf("%+v: %v", actions, err)
	}
}

func TestComputerRejectsWholeInvalidBatch(t *testing.T) {
	for _, bad := range []string{
		`null`, `{}`, `{"type":"open"}`, `{"type":"open_app","text":"/Applications/Example.app"}`, `{"type":"click","x":1,"button":"left"}`,
		`{"type":"click","x":1,"y":1,"button":"invalid"}`,
		`{"type":"click","x":1,"y":1,"button":"left","keys":["B"]}`,
		`{"type":"move","x":200,"y":0}`, `{"type":"move","x":1.5,"y":1}`,
		`{"type":"scroll","x":0,"y":0,"scroll_y":2}`,
		`{"type":"drag","path":[{"x":4,"y":4},{"x":-1,"y":1}]}`,
		`{"type":"keypress","keys":[]}`, `{"type":"keypress","keys":["unknown"]}`,
		`{"type":"type","text":""}`, `{"type":"screenshot","text":"ignored"}`,
	} {
		if _, err := parse(batch(click+","+bad), image.Pt(200, 100)); err == nil {
			t.Errorf("accepted %s", bad)
		}
	}
	for _, args := range []map[string]any{batch(""), batch(strings.Repeat(screenshot+",", maxActions) + screenshot), {"actions": batch(click)["actions"], "pending_safety_checks": []any{map[string]any{"id": "blocked"}}}} {
		if _, err := parse(args, image.Pt(200, 100)); err == nil {
			t.Errorf("accepted invalid batch %v", args)
		}
	}
}

func TestComputerRejectsStaleInput(t *testing.T) {
	for _, mode := range []string{"denied", "no review", "next turn", "changed before", "changed during approval", "changed between inputs", "cancelled"} {
		t.Run(mode, func(t *testing.T) {
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			f := newSurface()
			s := New(ctx, f, nil)
			defer s.Close()
			opts := Options{Function: true, Approve: func(_ context.Context, _ Update) (bool, error) {
				if mode == "changed during approval" {
					f.view.Origin.X++
				}
				if mode == "cancelled" {
					cancel()
				}
				return mode != "denied", nil
			}}
			if mode == "no review" {
				opts.Approve = nil
			}
			control := s.Tool(opts)
			if control.NativeComputer {
				t.Fatal("expected function fallback")
			}
			if _, err := control.Execute(ctx, batch(screenshot)); err != nil {
				t.Fatal(err)
			}
			want := 0
			switch mode {
			case "changed before":
				f.view.Size.X++
			case "next turn":
				ctx = hook.WithRuntime(ctx, hook.Runtime{TurnID: "another"})
			case "changed between inputs":
				want = 1
				f.afterInput = func() { f.view.Document = "changed" }
			}
			if _, err := control.Execute(ctx, batch(click+","+click)); err == nil || len(f.inputs) != want {
				t.Fatalf("err=%v inputs=%v", err, f.inputs)
			}
			if _, err := control.Execute(ctx, batch(click)); err == nil || len(f.inputs) != want {
				t.Fatal("failed batch authorized blind retry")
			}
		})
	}
}

func TestCloseCancelsComputerApprovalAndRevokesPinnedTool(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		f := newSurface()
		s := New(t.Context(), f, nil)
		started := make(chan struct{})
		control := s.Tool(Options{Approve: func(ctx context.Context, _ Update) (bool, error) {
			close(started)
			<-ctx.Done()
			return false, ctx.Err()
		}})
		if _, err := control.Execute(t.Context(), batch(screenshot)); err != nil {
			t.Fatal(err)
		}
		done := make(chan error, 1)
		go func() { _, err := control.Execute(t.Context(), batch(click)); done <- err }()
		<-started
		s.Close()
		if err := <-done; !errors.Is(err, context.Canceled) || !f.closed || len(f.inputs) != 0 {
			t.Fatalf("close: %v, %#v", err, f)
		}
		if _, err := control.Execute(t.Context(), batch(screenshot)); err == nil {
			t.Fatal("pinned tool worked after close")
		}
	})
}

func TestComputerViewOnlyRefusesInput(t *testing.T) {
	f := newSurface()
	s := New(t.Context(), f, nil)
	defer s.Close()
	control := s.Tool(Options{ViewOnly: true, Approve: func(context.Context, Update) (bool, error) { return true, nil }})
	schema, err := json.Marshal(control.Parameters)
	if err != nil || strings.Contains(string(schema), "click") {
		t.Fatalf("view only declares input: %s", schema)
	}
	look := func() {
		t.Helper()
		if result, err := control.Execute(t.Context(), batch(screenshot)); err != nil || len(result.Content) != 1 {
			t.Fatalf("screenshot: %v", err)
		}
	}
	look()
	for _, actions := range []string{click, screenshot + "," + click, `{"type":"keypress","keys":["A"]}`} {
		if _, err := control.Execute(t.Context(), batch(actions)); err == nil || !strings.Contains(err.Error(), "turned off") {
			t.Fatalf("%s: %v", actions, err)
		}
	}
	look()
	if len(f.inputs) != 0 {
		t.Fatalf("input reached the surface: %+v", f.inputs)
	}
}
