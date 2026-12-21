package browser

import (
	"fmt"
	"image"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/adrianliechti/wingman-agent/pkg/harness/tool/computer"
)

func TestComputerPage(t *testing.T) {
	var external atomic.Int32
	other := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { external.Add(1) }))
	defer other.Close()
	page := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html")
		fmt.Fprintf(w, `<!doctype html><title>Ready</title><body style="margin:0;height:1800px">
		<input style="width:160px;height:50px" oninput="document.title=this.value">
		<script>fetch("%s").catch(()=>{});document.addEventListener("wheel",e=>document.title="wheel "+e.deltaY)</script></body>`, other.URL)
	}))
	defer page.Close()
	ctx := t.Context()
	for _, raw := range []string{"file:///tmp/secret", "javascript:alert(1)", "http://some:secret@localhost/"} {
		if s, err := ComputerPage(ctx, raw); err == nil {
			s.Close()
			t.Fatalf("accepted %s", raw)
		}
	}
	s, err := ComputerPage(ctx, page.URL)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	v, err := s.View()
	if err != nil || v.Size != image.Pt(1024, 720) || !strings.HasPrefix(v.Target, page.URL) {
		t.Fatalf("view %+v: %v", v, err)
	}
	input := func(a computer.Action) {
		t.Helper()
		if err := s.Input(ctx, v, a); err != nil {
			t.Fatalf("%s: %v", a.Type, err)
		}
	}
	input(computer.Action{Type: "click", Button: "left", Point: image.Pt(30, 20)})
	input(computer.Action{Type: "type", Text: "Initial"})
	tab := s.(*computerPage).scout.Active().Page
	if title := tab.Title(); title != "Initial" {
		t.Fatalf("text did not reach field: %q", title)
	}
	input(computer.Action{Type: "keypress", Keys: []string{"ctrl", "a"}})
	input(computer.Action{Type: "type", Text: "New text"})
	if title := tab.Title(); title != "New text" {
		t.Fatalf("select-all failed: %q", title)
	}
	input(computer.Action{Type: "scroll", Point: image.Pt(300, 300), Scroll: image.Pt(0, 60)})
	if title := tab.Title(); title != "wheel 60" {
		t.Fatalf("wheel event not delivered: %q", title)
	}
	if n := external.Load(); n != 0 {
		t.Fatalf("page accessed an unshared origin %d times", n)
	}
}
