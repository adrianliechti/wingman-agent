package server

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"slices"
	"strings"
	"testing"
)

func TestIndexTable(t *testing.T) {
	var csv, lines strings.Builder
	csv.WriteString("\ufeffsep=;\r\nname;value\r\n")
	lines.WriteString("\ufeff\r\n")
	for i := range 130 {
		fmt.Fprintf(&csv, "row%d;\"é;with\r\nquoted \"\"value\"\"\"\r\n", i)
		fmt.Fprintf(&lines, "{\"name\":\"row%d\",\"value\":[1,2]}\r\n", i)
	}
	lines.WriteString(`{"late":true}`)
	for _, test := range []struct {
		body, sep, first string
		rows             int64
		cols             []string
	}{
		{csv.String(), ";", "row64;", 130, []string{"name", "value"}},
		{lines.String(), "", `{"name":"row64"`, 131, []string{"name", "value", "late"}},
	} {
		index, err := indexTable(t.Context(), strings.NewReader(test.body), test.sep, true)
		if err != nil {
			t.Fatal(err)
		}
		if index.RowCount != test.rows || !slices.Equal(index.Columns, test.cols) || len(index.Offsets) != 4 || !strings.HasPrefix(test.body[index.Offsets[1]:], test.first) || index.Offsets[3] != int64(len(test.body)) {
			t.Fatalf("bad index: %+v", index)
		}
	}
	if _, err := indexTable(t.Context(), strings.NewReader("{}\n\n{bad}"), "", true); err == nil || !strings.Contains(err.Error(), "line 3") {
		t.Fatalf("bad JSON error: %v", err)
	}
}

func TestWorkspaceTableFiles(t *testing.T) {
	data, err := os.ReadFile("../internal/parquet/testdata/pages.parquet")
	if err != nil {
		t.Fatal(err)
	}
	app, _ := newWorkspaceTestApp(t, map[string]string{"table.parquet": string(data)})
	for _, method := range []string{"GET", "POST"} {
		name, body := "table.parquet", ""
		if method == "POST" {
			name, body = "unmounted.parquet", string(data)
		}
		rec := httptest.NewRecorder()
		req := httptest.NewRequest(method, "http://localhost/api/workspace/parquet?path="+name+"&start=336775", strings.NewReader(body))
		serveTestHTTP(app, rec, req)
		var page struct {
			Rows     [][]*string
			RowCount int64
			Start    int64
		}
		if rec.Code != http.StatusOK || json.Unmarshal(rec.Body.Bytes(), &page) != nil || page.Start != 336775 || page.RowCount != 336776 || len(page.Rows) != 1 || *page.Rows[0][0] != "omega" {
			t.Fatalf("bad page: %d %s", rec.Code, rec.Body)
		}
	}
	for _, path := range []string{"parquet?path=../outside&start=0", "table-index?path=../outside", "parquet?path=table.parquet&start=-1", "table-index?path=table.parquet&separator=xx", "extract?path=../outside.rtf"} {
		rec := httptest.NewRecorder()
		serveTestHTTP(app, rec, httptest.NewRequest("GET", "http://localhost/api/workspace/"+path, nil))
		if rec.Code != http.StatusBadRequest {
			t.Errorf("%s: %d", path, rec.Code)
		}
	}
}
