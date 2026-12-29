package server

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"sync"
	"testing"

	"github.com/adrianliechti/wingman-agent/internal/testenv"
	"github.com/adrianliechti/wingman-agent/pkg/settings"
)

func settingsRequest(s *Server, method, body string) *httptest.ResponseRecorder {
	r := httptest.NewRequest(method, "/api/settings", strings.NewReader(body))
	w := httptest.NewRecorder()
	s.handleSettings(w, r)
	return w
}

func TestSettingsPersistAndMergeAcrossWindows(t *testing.T) {
	testenv.WingmanHome(t)
	if _, err := settings.Update(func(s *settings.Settings) {
		s.AddWorkspace("private")
		s.ReviewExtraPolicy = "private"
		s.TUIDiffPanelHidden = true
	}); err != nil {
		t.Fatal(err)
	}
	request := func(s *Server, method, body, want string) {
		t.Helper()
		w := settingsRequest(s, method, body)
		var got, expected map[string]any
		if w.Code != http.StatusOK || json.Unmarshal(w.Body.Bytes(), &got) != nil ||
			json.Unmarshal([]byte(want), &expected) != nil || !reflect.DeepEqual(got, expected) {
			t.Fatalf("%s %s: got %d %s, want %s", method, body, w.Code, w.Body, want)
		}
	}
	a, b := &Server{}, &Server{}
	request(a, http.MethodGet, "", `{}`)
	const initial = `{"sessions":{"groupBy":"folder","sections":{"project:file:///a":{"sortBy":"title"}}},"editor":{"wrap":true,"sizes":[2,4]}}`
	request(a, http.MethodPatch, initial, initial)
	const merged = `{"sessions":{"groupBy":"folder","sections":{"project:file:///a":{"sortBy":"title","show":"unread"},"today":{"activity":"month"}}},"editor":{"wrap":true,"sizes":[8]}}`
	request(b, http.MethodPatch, `{"sessions":{"sections":{"project:file:///a":{"show":"unread"},"today":{"activity":"month"}}},"editor":{"sizes":[8]}}`, merged)
	request(&Server{}, http.MethodGet, "", merged)
	request(a, http.MethodPatch, `{"sessions":{"sections":{"project:file:///a":{"show":null},"today":null}},"editor":{"sizes":[2,4]}}`, initial)
	request(b, http.MethodPatch, `{"sessions":{"sections":{"project:file:///a":null},"groupBy":null},"editor":null}`, `{}`)
	request(a, http.MethodPatch, `{"review.extraPolicy":"changed","workspaces":[]}`, `{"review.extraPolicy":"changed","workspaces":[]}`)
	loaded, err := settings.Load()
	if err != nil || loaded.ReviewExtraPolicy != "private" || !loaded.TUIDiffPanelHidden || !reflect.DeepEqual(loaded.Workspaces, []string{"private"}) {
		t.Fatalf("unrelated settings changed: %+v, %v", loaded, err)
	}
}

func TestSettingsConcurrentSectionChanges(t *testing.T) {
	testenv.WingmanHome(t)
	var writes sync.WaitGroup
	for _, patch := range []string{
		`{"sessions":{"groupBy":"date"}}`,
		`{"sessions":{"sections":{"today":{"sortBy":"title"}}}}`,
		`{"sessions":{"sections":{"today":{"show":"unread"}}}}`,
		`{"sessions":{"sections":{"older":{"activity":"month"}}}}`,
	} {
		writes.Go(func() {
			if w := settingsRequest(&Server{}, http.MethodPatch, patch); w.Code != http.StatusOK {
				t.Errorf("save %s: %d %s", patch, w.Code, w.Body)
			}
		})
	}
	writes.Wait()
	w := settingsRequest(&Server{}, http.MethodGet, "")
	const want = `{"sessions":{"groupBy":"date","sections":{"older":{"activity":"month"},"today":{"show":"unread","sortBy":"title"}}}}`
	if strings.TrimSpace(w.Body.String()) != want {
		t.Fatalf("concurrent changes: %s, want %s", w.Body, want)
	}
}

func TestSettingsRejectBadRequestsAndPreserveBrokenConfig(t *testing.T) {
	home := testenv.WingmanHome(t)
	s := &Server{}
	for _, body := range []string{`{`, `null`, `[]`, `"x"`, `{} {}`, `{"key":"` + strings.Repeat("x", 1<<16) + `"}`} {
		if w := settingsRequest(s, http.MethodPatch, body); w.Code != http.StatusBadRequest {
			t.Fatalf("expected bad request, got %d %s", w.Code, w.Body)
		}
	}
	path := filepath.Join(home, "config.json")
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Fatal("a rejected update wrote the settings file")
	}
	if err := os.WriteFile(path, []byte("{"), 0o600); err != nil {
		t.Fatal(err)
	}
	for _, method := range []string{http.MethodGet, http.MethodPatch} {
		if w := settingsRequest(s, method, `{"sessions":{"groupBy":"agent"}}`); w.Code != http.StatusInternalServerError {
			t.Fatalf("%s: got %d %s", method, w.Code, w.Body)
		}
	}
	if data, err := os.ReadFile(path); err != nil || string(data) != "{" {
		t.Fatalf("broken config was overwritten: %s, %v", data, err)
	}
}
