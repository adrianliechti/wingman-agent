package parquet

import (
	"encoding/binary"
	"fmt"
	"math/bits"
	"strconv"
)

// hybrid reads a slice of an RLE/bit-packed stream. For definition levels
// (one bit for a flat, optional field) count non-null values skipped before
// the slice so we can address the corresponding encoded values directly.
func hybrid(data []byte, width, skip, count int) ([]int, int, error) {
	if width < 0 || width > 32 {
		return nil, 0, errFormat
	}
	result := make([]int, 0, count)
	present := 0
	for len(result) < count {
		header, n := binary.Uvarint(data)
		if n <= 0 || header < 2 || header > 1<<32 {
			return nil, 0, errFormat
		}
		data = data[n:]
		run := int(header >> 1)
		if header&1 == 0 {
			k := (width + 7) / 8
			if len(data) < k {
				return nil, 0, errFormat
			}
			v := 0
			for i, b := range data[:k] {
				v |= int(b) << (8 * i)
			}
			data = data[k:]
			if width == 1 && v > 1 {
				return nil, 0, errFormat
			}
			before := min(skip, run)
			if width == 1 {
				present += before * v
			}
			skip -= before
			for range min(run-before, count-len(result)) {
				result = append(result, v)
			}
			continue
		}
		// A packed group contains eight values, occupying width bytes.
		if width > 0 && run > len(data)/width {
			return nil, 0, errFormat
		}
		packed := data[:run*width]
		data = data[run*width:]
		run *= 8
		before := min(skip, run)
		skip -= before
		if width == 1 {
			for _, b := range packed[:before/8] {
				present += bits.OnesCount8(b)
			}
			if k := before % 8; k > 0 {
				present += bits.OnesCount8(packed[before/8] & ((1 << k) - 1))
			}
		}
		end := min(run, before+count-len(result))
		for i := before; i < end; i++ {
			v := uint64(0)
			offset := i * width
			for j, b := range packed[offset/8 : (offset+width+7)/8] {
				v |= uint64(b) << (8 * j)
			}
			result = append(result, int((v>>(offset%8))&((1<<width)-1)))
		}
	}
	return result, present, nil
}

func splitLength(data []byte) ([]byte, []byte, error) {
	if len(data) < 4 {
		return nil, nil, errFormat
	}
	n := int(binary.LittleEndian.Uint32(data))
	if n < 0 || n > len(data)-4 {
		return nil, nil, errFormat
	}
	return data[4 : 4+n], data[4+n:], nil
}

type chunk struct {
	column
	codec int64
	dict  *plain
}

// V2 leaves the level streams uncompressed. V1 includes them, together with
// their byte lengths, in the compressed page.
func (ch *chunk) page(header fields, src []byte, skip int, dst [][]*string, col int) error {
	size := int(header.number(2))
	h := header.object(5)
	var data, levels []byte
	var encoding int64
	var err error
	if v2 := header.object(8); v2 != nil {
		h = v2
		encoding = h.number(4)
		n := int(h.number(5))
		if h.number(6) != 0 || n < 0 || n > size || n > len(src) {
			return errFormat
		}
		levels, src = src[:n], src[n:]
		codec := ch.codec
		if h[7] == false {
			codec = 0
		}
		data, err = decompress(src, codec, size-n)
	} else {
		data, err = decompress(src, ch.codec, size)
		if err != nil {
			return err
		}
		if d := header.object(7); d != nil {
			if d.number(1) < 0 || d.number(1) > maxValues {
				return errFormat
			}
			ch.dict = &plain{column: ch.column, data: data, count: int(d.number(1))}
			return nil
		}
		encoding = h.number(2)
		if ch.optional {
			if h.number(3) != 3 {
				return fmt.Errorf("unsupported definition level encoding %d", h.number(3))
			}
			levels, data, err = splitLength(data)
		}
	}
	if err != nil {
		return err
	}
	var present []int
	first, count := skip, len(dst)
	if ch.optional {
		present, first, err = hybrid(levels, 1, skip, len(dst))
		if err != nil {
			return err
		}
		count = 0
		for _, v := range present {
			count += v
		}
	}
	if count == 0 {
		return nil
	}
	values := &plain{column: ch.column, data: data, count: int(h.number(1))}
	var indexes []int
	switch encoding {
	case 0: // PLAIN
	case 2, 8: // PLAIN_DICTIONARY, RLE_DICTIONARY
		if ch.dict == nil || len(data) == 0 {
			return errFormat
		}
		values = ch.dict
		indexes, _, err = hybrid(data[1:], int(data[0]), first, count)
	case 3: // RLE booleans
		if ch.kind != 0 {
			return errFormat
		}
		b, _, e := splitLength(data)
		if e != nil {
			return e
		}
		indexes, _, err = hybrid(b, 1, first, count)
	default:
		return fmt.Errorf("unsupported Parquet encoding %d", encoding)
	}
	if err != nil {
		return err
	}
	j := 0
	for i, row := range dst {
		if present != nil && present[i] == 0 {
			continue
		}
		index := first + j
		if indexes != nil {
			index = indexes[j]
		}
		var text string
		if encoding == 3 {
			text = strconv.FormatBool(index != 0)
		} else {
			text, err = values.at(index)
			if err != nil {
				return err
			}
		}
		row[col] = &text
		j++
	}
	return nil
}
