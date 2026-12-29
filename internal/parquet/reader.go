package parquet

import (
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"strings"
)

const (
	maxFooter  = 8 << 20
	maxPage    = 16 << 20
	maxValues  = 8 << 20
	maxColumns = 100
	MaxRows    = 512
)

type Table struct {
	Columns  []string    `json:"columns"`
	Types    []string    `json:"types"`
	Rows     [][]*string `json:"rows"`
	Start    int64       `json:"start"`
	RowCount int64       `json:"rowCount"`
	Warning  string      `json:"warning,omitempty"`
}

// Read reads only the footer, dictionaries and pages intersecting the
// requested rows. An unsupported file can still provide its schema.
func Read(ctx context.Context, r io.ReaderAt, size, start int64, limit int) (*Table, error) {
	if start < 0 || limit < 1 || limit > MaxRows {
		return nil, errors.New("invalid row range")
	}
	var magic [4]byte
	var tail [8]byte
	if size < 12 {
		return nil, errFormat
	}
	if _, err := r.ReadAt(magic[:], 0); err != nil {
		return nil, err
	}
	if _, err := r.ReadAt(tail[:], size-8); err != nil {
		return nil, err
	}
	if string(tail[4:]) == "PARE" {
		return nil, errors.New("encrypted Parquet files cannot be previewed")
	}
	if string(magic[:]) != "PAR1" || string(tail[4:]) != "PAR1" {
		return nil, errors.New("missing Parquet header or footer")
	}
	n := int64(binary.LittleEndian.Uint32(tail[:]))
	if n <= 0 || n > size-12 {
		return nil, errFormat
	}
	if n > maxFooter {
		return nil, errors.New("Parquet metadata exceeds the 8 MB preview limit")
	}
	end := size - 8 - n
	footer := compact{data: make([]byte, n), left: 500_000}
	if _, err := r.ReadAt(footer.data, end); err != nil {
		return nil, err
	}
	f, err := footer.structFields(0)
	if err != nil {
		return nil, fmt.Errorf("invalid Parquet metadata: %w", err)
	}
	total := f.number(3)
	if total < 0 || total > 1<<53-1 || f[3] == nil {
		return nil, errFormat
	}
	schema := f.list(2)
	if len(schema) < 2 {
		return nil, errFormat
	}
	t := &Table{RowCount: total, Start: min(start, total), Rows: [][]*string{}}
	var cols []column
	for _, item := range schema[1:] {
		s, _ := item.(fields)
		if s.number(5) != 0 || s.number(3) == 2 {
			return nil, errors.New("nested and repeated Parquet columns cannot be previewed")
		}
		if len(cols) >= maxColumns {
			t.Warning = fmt.Sprintf("Showing the first %d columns", maxColumns)
			break
		}
		col, err := parseColumn(s)
		if err != nil {
			return nil, err
		}
		cols = append(cols, col)
		t.Columns = append(t.Columns, col.name)
		t.Types = append(t.Types, col.logical)
	}
	rows := min(int64(limit), total-t.Start)
	for range rows {
		t.Rows = append(t.Rows, make([]*string, len(cols)))
	}
	reader := pageReader{ctx: ctx, r: r, end: end, budget: 128 << 20, headers: 16384}
	var base int64
	for _, item := range f.list(4) {
		group, _ := item.(fields)
		count := group.number(3)
		if count < 0 || count > total-base {
			return nil, errFormat
		}
		if base >= t.Start+rows {
			break
		}
		if base+count > t.Start {
			left, right := max(base, t.Start), min(base+count, t.Start+rows)
			chunks := group.list(1)
			if len(chunks) < len(cols) {
				return nil, errFormat
			}
			for i, col := range cols {
				meta, _ := chunks[i].(fields)
				if len(meta.text(1)) > 0 {
					return nil, errors.New("external Parquet column files cannot be previewed")
				}
				m := meta.object(3)
				if m == nil || m.number(1) != col.kind || m.number(5) != count {
					return nil, errFormat
				}
				if err := reader.readColumn(m, col, left-base, t.Rows[left-t.Start:right-t.Start], i); err != nil {
					if ctx.Err() != nil {
						return nil, ctx.Err()
					}
					t.Warning = fmt.Sprintf("Schema only. Column %q: %v", col.name, err)
					t.Rows = [][]*string{}
					return t, nil
				}
			}
		}
		base += count
	}
	if base < t.Start+rows {
		return nil, errFormat
	}
	return t, nil
}

type pageReader struct {
	ctx     context.Context
	r       io.ReaderAt
	end     int64
	budget  int64
	headers int
}

func (r *pageReader) header(pos, end int64) (fields, int64, error) {
	for size := int64(256); size <= 64<<10; size *= 4 {
		buf := make([]byte, min(size, end-pos))
		if _, err := r.r.ReadAt(buf, pos); err != nil {
			return nil, 0, err
		}
		c := compact{data: buf, left: 4096}
		h, err := c.structFields(0)
		if err == nil {
			return h, pos + int64(len(buf)-len(c.data)), nil
		}
		if !errors.Is(err, io.ErrUnexpectedEOF) || int64(len(buf)) == end-pos {
			return nil, 0, err
		}
	}
	return nil, 0, errors.New("Parquet page header exceeds the preview limit")
}

func (r *pageReader) readColumn(m fields, col column, skip int64, dst [][]*string, index int) error {
	pos := m.number(9)
	if offset := m.number(11); offset > 0 && offset < pos {
		pos = offset
	}
	n := m.number(7)
	if pos < 4 || n <= 0 || n > r.end-pos {
		return errFormat
	}
	end := pos + n
	ch := chunk{column: col, codec: m.number(4)}
	for len(dst) > 0 && pos < end {
		if err := r.ctx.Err(); err != nil {
			return err
		}
		r.headers--
		if r.headers < 0 {
			return errors.New("too many pages in this row group")
		}
		h, offset, err := r.header(pos, end)
		if err != nil {
			return err
		}
		size, compressed := h.number(2), h.number(3)
		if size < 0 || compressed < 0 || compressed > end-offset {
			return errFormat
		}
		pos = offset + compressed
		var count int64
		switch h.number(1) {
		case 0:
			count = h.object(5).number(1)
		case 1:
			continue // index page
		case 2:
			if h.object(7) == nil {
				return errFormat
			}
		case 3:
			count = h.object(8).number(1)
		default:
			return errFormat
		}
		if count < 0 || count > maxValues {
			return errors.New("too many values in a page")
		}
		if h.number(1) != 2 && skip >= count {
			skip -= count
			continue
		}
		r.budget -= size + compressed
		if size > maxPage || compressed > maxPage || r.budget < 0 {
			return errors.New("page data exceeds the preview limit")
		}
		src := make([]byte, compressed)
		if _, err := r.r.ReadAt(src, offset); err != nil {
			return err
		}
		if h.number(1) == 2 {
			if err := ch.page(h, src, 0, nil, index); err != nil {
				return err
			}
			continue
		}
		length := min(count-skip, int64(len(dst)))
		if err := ch.page(h, src, int(skip), dst[:length], index); err != nil {
			return err
		}
		skip = 0
		dst = dst[length:]
	}
	if len(dst) > 0 {
		return errFormat
	}
	return nil
}

func IsFile(name string) bool {
	lower := strings.ToLower(name)
	return strings.HasSuffix(lower, ".parquet") || strings.HasSuffix(lower, ".parq") || strings.HasSuffix(lower, ".pq")
}
