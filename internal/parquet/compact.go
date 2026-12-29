// Package parquet reads bounded windows of flat Parquet files for previews.
// It never follows file paths from the metadata.
package parquet

import (
	"encoding/binary"
	"errors"
	"io"
)

// Parquet stores both its footer and page headers as Thrift Compact structs.
// Keep binary fields as slices into the input and bound aggregate complexity
// before allocating any lists from file-provided lengths.
type fields map[int]any

func (f fields) number(id int) int64 {
	n, _ := f[id].(int64)
	return n
}
func (f fields) object(id int) fields {
	obj, _ := f[id].(fields)
	return obj
}
func (f fields) list(id int) []any {
	list, _ := f[id].([]any)
	return list
}
func (f fields) text(id int) string {
	b, _ := f[id].([]byte)
	return string(b)
}

type compact struct {
	data []byte
	left int
}

var errFormat = errors.New("invalid Parquet data")

func (c *compact) take(n int) ([]byte, error) {
	if n < 0 || n > len(c.data) {
		return nil, io.ErrUnexpectedEOF
	}
	b := c.data[:n]
	c.data = c.data[n:]
	return b, nil
}
func (c *compact) uint() (uint64, error) {
	v, n := binary.Uvarint(c.data)
	if n <= 0 {
		return 0, io.ErrUnexpectedEOF
	}
	c.data = c.data[n:]
	return v, nil
}

func zigzag(v uint64) int64 { return int64(v>>1) ^ -int64(v&1) }

func (c *compact) structFields(depth int) (fields, error) {
	f := fields{}
	id := 0
	for {
		header, err := c.take(1)
		if err != nil {
			return nil, err
		}
		if header[0] == 0 {
			return f, nil
		}
		if delta := int(header[0] >> 4); delta != 0 {
			id += delta
		} else {
			v, err := c.uint()
			if err != nil {
				return nil, err
			}
			id = int(zigzag(v))
		}
		v, err := c.value(header[0]&15, depth+1)
		if err != nil {
			return nil, err
		}
		f[id] = v
	}
}

func (c *compact) value(kind byte, depth int) (any, error) {
	c.left--
	if depth > 24 || c.left < 0 {
		return nil, errors.New("Parquet metadata exceeds the preview limit")
	}
	switch kind {
	case 1, 2:
		return kind == 1, nil
	case 3:
		b, err := c.take(1)
		if err != nil {
			return nil, err
		}
		return int64(b[0]), nil
	case 4, 5, 6:
		n, err := c.uint()
		return zigzag(n), err
	case 7:
		return c.take(8)
	case 8:
		n, err := c.uint()
		if err != nil || n > uint64(len(c.data)) {
			return nil, io.ErrUnexpectedEOF
		}
		return c.take(int(n))
	case 9, 10:
		b, err := c.take(1)
		if err != nil {
			return nil, err
		}
		n := uint64(b[0] >> 4)
		if n == 15 {
			n, err = c.uint()
			if err != nil {
				return nil, err
			}
		}
		if n > uint64(c.left) || n > uint64(len(c.data)) {
			return nil, errFormat
		}
		t := b[0] & 15
		if t == 1 || t == 2 {
			t = 3
		} // Lists store boolean values as bytes.
		out := make([]any, int(n))
		for i := range out {
			out[i], err = c.value(t, depth+1)
			if err != nil {
				return nil, err
			}
		}
		return out, nil
	case 12:
		return c.structFields(depth)
	default:
		return nil, errFormat
	}
}
