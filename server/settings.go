package server

import (
	"encoding/json"
	"io"
	"net/http"

	"github.com/adrianliechti/wingman-agent/pkg/settings"
	types "github.com/microsoft/agent-host-protocol/clients/go/ahptypes"
)

// The UI owns the shape and defaults of its settings. Keep other config
// such as recent folders and review policy out of both reads and writes.
func (s *Server) handleSettings(w http.ResponseWriter, r *http.Request) {
	var value settings.Settings
	var err error
	switch r.Method {
	case http.MethodGet:
		value, err = settings.Load()
	case http.MethodPatch:
		var patch map[string]any
		decoder := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<16))
		if decoder.Decode(&patch) != nil || patch == nil || decoder.Decode(new(any)) != io.EOF {
			http.Error(w, "expected a settings object", http.StatusBadRequest)
			return
		}
		value, err = settings.Update(func(value *settings.Settings) {
			value.PatchUI(patch)
		})
	default:
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	if err != nil {
		http.Error(w, "could not access settings", http.StatusInternalServerError)
		return
	}
	if h := s.frontServer().host; r.Method == http.MethodPatch && h != nil {
		// No workspace ID: every local window shares these settings.
		h.mu.Lock()
		h.notifyRoot("x-wingman/workspaceChanged", map[string]any{
			"channel": types.RootResourceURI, "event": Frame{Type: EvtSettingsChanged},
		})
		h.mu.Unlock()
	}
	if value.UI == nil {
		value.UI = map[string]any{}
	}
	writeJSON(w, value.UI)
}
