package server

import (
	"bufio"
	"bytes"
	"context"
	"encoding/csv"
	"encoding/json/jsontext"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"strings"

	"github.com/adrianliechti/wingman-agent/internal/parquet"
)

func (s *Server) handleParquet(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	name := q.Get("path")
	start, err := strconv.ParseInt(q.Get("start"), 10, 64)
	if err != nil || start < 0 {
		http.Error(w, "Invalid row number.", http.StatusBadRequest)
		return
	}
	var source io.ReaderAt
	var size int64
	if r.Method == http.MethodPost {
		data, ok := s.previewBytes(w, r, name)
		if !ok {
			return
		}
		source, size = bytes.NewReader(data), int64(len(data))
	} else {
		file, info := s.openPreviewFile(w, name)
		if file == nil {
			return
		}
		defer file.Close()
		source, size = file, info.Size()
	}
	table, err := parquet.Read(r.Context(), source, size, start, 256)
	if err != nil {
		http.Error(w, "Could not preview Parquet file: "+err.Error(), http.StatusUnprocessableEntity)
		return
	}
	writeJSON(w, table)
}

// The browser keeps a sparse index and requests aligned byte ranges from
// /content. A CSV record can span many physical lines, so arbitrary byte
// boundaries (or simply counting newlines) would give the wrong rows.
const (
	tableBlock     = 64
	tableColumns   = 100
	maxTableRecord = 2 << 20
)

type tableIndex struct {
	Offsets   []int64  `json:"offsets"`
	Columns   []string `json:"columns"`
	RowCount  int64    `json:"rowCount"`
	Kind      string   `json:"kind,omitempty"`
	Truncated bool     `json:"truncated,omitempty"`
}

func (s *Server) handleTableIndex(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	name, sep := q.Get("path"), q.Get("separator")
	if sep != "" && (len(sep) != 1 || !strings.Contains(",;\t|", sep)) {
		http.Error(w, "Invalid separator.", http.StatusBadRequest)
		return
	}
	var source io.Reader
	if r.Method == http.MethodPost {
		data, ok := s.previewBytes(w, r, name)
		if !ok {
			return
		}
		source = bytes.NewReader(data)
	} else {
		f, info := s.openPreviewFile(w, name)
		if f == nil {
			return
		}
		defer f.Close()
		source = io.NewSectionReader(f, 0, info.Size())
	}
	index, err := indexTable(r.Context(), source, sep, q.Get("header") == "1")
	if err != nil {
		http.Error(w, err.Error(), http.StatusUnprocessableEntity)
		return
	}
	writeJSON(w, index)
}

func (t *tableIndex) add(offset int64) error {
	if t.RowCount%tableBlock == 0 {
		if len(t.Offsets) >= 1<<20 {
			return errors.New("This table exceeds the preview limit of 67 million rows.")
		}
		t.Offsets = append(t.Offsets, offset)
	}
	t.RowCount++
	return nil
}
func (t *tableIndex) widen(width int) {
	if width > tableColumns {
		t.Truncated = true
	}
	for len(t.Columns) < min(width, tableColumns) {
		t.Columns = append(t.Columns, fmt.Sprintf("Column %d", len(t.Columns)+1))
	}
}

func indexTable(ctx context.Context, source io.Reader, sep string, header bool) (*tableIndex, error) {
	src := bufio.NewReaderSize(source, 64<<10)
	prefix, _ := src.Peek(10)
	var base int64
	if bytes.HasPrefix(prefix, []byte("\xef\xbb\xbf")) {
		base = 3
		prefix = prefix[3:]
	}
	if sep != "" && len(prefix) >= 6 && strings.EqualFold(string(prefix[:4]), "sep=") && strings.ContainsRune(",;\t|", rune(prefix[4])) && (prefix[5] == '\n' || prefix[5] == '\r') {
		base += 6
		if prefix[5] == '\r' && len(prefix) > 6 && prefix[6] == '\n' {
			base++
		}
	}
	_, _ = src.Discard(int(base))
	index := &tableIndex{Columns: []string{}}
	limited := &io.LimitedReader{R: src}
	if sep == "" {
		return index, index.indexJSONLines(ctx, limited, base)
	}
	c := csv.NewReader(limited)
	c.FieldsPerRecord = -1
	c.ReuseRecord = true
	c.Comma = rune(sep[0])
	for {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		limited.N = maxTableRecord + 1
		start := c.InputOffset()
		fields, err := c.Read()
		if limited.N == 0 || c.InputOffset()-start > maxTableRecord {
			return nil, errors.New("A record is larger than the 2 MB preview limit.")
		}
		if err == io.EOF {
			break
		}
		if err != nil {
			return nil, fmt.Errorf("Invalid delimited data: %w", err)
		}
		index.widen(len(fields))
		if header {
			header = false
			for i, key := range fields[:len(index.Columns)] {
				if key != "" {
					index.Columns[i] = key[:min(len(key), 4096)]
				}
			}
		} else if err := index.add(base + start); err != nil {
			return nil, err
		}
	}
	index.Offsets = append(index.Offsets, base+c.InputOffset())
	return index, nil
}

// Keep object keys in file order, including keys introduced after the first
// block. Skip values without decoding them into a second, in-memory table.
func (t *tableIndex) indexJSONLines(ctx context.Context, src *io.LimitedReader, offset int64) error {
	reader := bufio.NewReaderSize(src, 64<<10)
	keys := map[string]bool{}
	var input bytes.Reader
	decoder := jsontext.NewDecoder(&input)
	for line := 1; ; line++ {
		if err := ctx.Err(); err != nil {
			return err
		}
		src.N = maxTableRecord + 1
		raw, err := reader.ReadBytes('\n')
		if src.N == 0 || len(raw) > maxTableRecord {
			return fmt.Errorf("JSON line %d exceeds the 2 MB preview limit.", line)
		}
		if err != nil && err != io.EOF {
			return err
		}
		if len(raw) == 0 {
			break
		}
		pos := offset
		offset += int64(len(raw))
		raw = bytes.TrimSpace(raw)
		if len(raw) == 0 {
			continue
		}
		input.Reset(raw)
		decoder.Reset(&input)
		if err := t.jsonColumns(decoder, keys); err != nil || decoder.PeekKind() != 0 || decoder.InputOffset() != int64(len(raw)) {
			return fmt.Errorf("Invalid JSON on line %d.", line)
		}
		if err := t.add(pos); err != nil {
			return err
		}
	}
	t.Offsets = append(t.Offsets, offset)
	if len(t.Columns) == 0 || t.Kind == "value" {
		t.Kind = "value"
		t.Columns = []string{"Value"}
	}
	return nil
}

func (t *tableIndex) jsonColumns(d *jsontext.Decoder, keys map[string]bool) error {
	kind := "value"
	switch d.PeekKind() {
	case '{':
		kind = "object"
	case '[':
		kind = "array"
	}
	if t.Kind == "" {
		t.Kind = kind
	}
	if t.Kind != kind {
		t.Kind = "value"
	}
	if t.Kind == "value" {
		return d.SkipValue()
	}
	if _, err := d.ReadToken(); err != nil {
		return err
	}
	width := 0
	for d.PeekKind() != '}' && d.PeekKind() != ']' {
		if kind == "object" {
			k, err := d.ReadToken()
			if err != nil {
				return err
			}
			key := k.String()
			if !keys[key] {
				if len(t.Columns) < tableColumns && len(key) <= 4096 {
					keys[key] = true
					t.Columns = append(t.Columns, key)
				} else {
					t.Truncated = true
				}
			}
		}
		if err := d.SkipValue(); err != nil {
			return err
		}
		width++
	}
	if kind == "array" {
		t.widen(width)
	}
	_, err := d.ReadToken()
	return err
}
