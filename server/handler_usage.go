package server

import (
	"encoding/json"
	"errors"
	"net/http"
	"os"
	"time"

	"github.com/adrianliechti/wingman-agent/pkg/layout"
)

// Wingman Desktop owns usage.json and replaces it atomically. Only expose its
// daily counters, never the contents of its request log or unrecognized fields.
type desktopUsageRow struct {
	Date         string `json:"date"`
	Model        string `json:"model"`
	Requests     int64  `json:"requests"`
	Errors       int64  `json:"errors"`
	InputTokens  int64  `json:"input_tokens"`
	OutputTokens int64  `json:"output_tokens"`
	CachedTokens int64  `json:"cached_tokens,omitempty"`
}

// ServeDesktopUsage reads machine-wide counters independently of any workspace.
func ServeDesktopUsage(w http.ResponseWriter, _ *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	path, err := layout.WingmanPath("usage.json")
	if err != nil {
		http.Error(w, "cannot locate Wingman Desktop usage", http.StatusInternalServerError)
		return
	}
	data, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		writeJSON(w, []desktopUsageRow{})
		return
	}
	var rows []desktopUsageRow
	if err != nil || json.Unmarshal(data, &rows) != nil {
		http.Error(w, "cannot read Wingman Desktop usage", http.StatusInternalServerError)
		return
	}

	// The activity calendar covers up to 53 weeks, ending today.
	now := time.Now()
	oldest, today := now.AddDate(0, 0, 1-53*7).Format(time.DateOnly), now.Format(time.DateOnly)
	recent := make([]desktopUsageRow, 0, len(rows))
	for _, row := range rows {
		if _, err := time.Parse(time.DateOnly, row.Date); err != nil || row.Date < oldest || row.Date > today {
			continue
		}
		if min(row.Requests, row.Errors, row.InputTokens, row.OutputTokens, row.CachedTokens) < 0 {
			continue
		}
		recent = append(recent, row)
	}
	writeJSON(w, recent)
}
