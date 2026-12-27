package server

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/adrianliechti/wingman-agent/internal/testenv"
)

func TestDesktopUsage(t *testing.T) {
	path := filepath.Join(testenv.WingmanHome(t), "usage.json")
	read := func(status int) string {
		t.Helper()
		w := httptest.NewRecorder()
		new(Server).handleUsage(w, httptest.NewRequest(http.MethodGet, "/api/usage", nil))
		if w.Code != status || w.Header().Get("Cache-Control") != "no-store" {
			t.Fatalf("unexpected response %d %v: %s", w.Code, w.Header(), w.Body.String())
		}
		return strings.TrimSpace(w.Body.String())
	}
	write := func(data string) {
		t.Helper()
		if err := os.WriteFile(path, []byte(data), 0600); err != nil {
			t.Fatal(err)
		}
	}

	if got := read(200); got != "[]" {
		t.Fatalf("without Desktop: %s", got)
	}
	now := time.Now()
	date := func(days int) string { return now.AddDate(0, 0, days).Format(time.DateOnly) }
	row := fmt.Sprintf(`{"date":"%s","model":"test","requests":5,"errors":1,"input_tokens":312,"output_tokens":4,"cached_tokens":20}`, date(0))
	data := fmt.Sprintf(`[%s,"unexpected":"private"},
		{"date":"%s","requests":2},
		{"date":"%s","requests":2},
		{"date":"%s","requests":-1},
		{"date":"invalid","requests":2}]`, row[:len(row)-1], date(-371), date(1), date(-1))
	write(data)
	if got := read(200); got != "["+row+"]" {
		t.Fatalf("expected one recent aggregate, got %s", got)
	}
	if got, err := os.ReadFile(path); err != nil || string(got) != data {
		t.Fatal("reading usage modified the Desktop file")
	}
	write("[invalid")
	if got := read(500); strings.Contains(got, path) {
		t.Fatalf("leaked local path: %s", got)
	}
}
