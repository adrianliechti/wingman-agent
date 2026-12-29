package parquet

import (
	"bytes"
	"compress/gzip"
	"encoding/binary"
	"fmt"
	"io"
)

func decompress(src []byte, codec int64, size int) ([]byte, error) {
	switch codec {
	case 0:
		if len(src) == size {
			return src, nil
		}
	case 1:
		return snappy(src, size)
	case 2:
		z, err := gzip.NewReader(bytes.NewReader(src))
		if err != nil {
			return nil, err
		}
		defer z.Close()
		b, err := io.ReadAll(io.LimitReader(z, int64(size)+1))
		if err != nil {
			return nil, err
		}
		if len(b) == size {
			return b, nil
		}
	case 7:
		return lz4(src, size)
	default:
		name := map[int64]string{3: "LZO", 4: "Brotli", 5: "framed LZ4", 6: "Zstandard"}[codec]
		if name == "" {
			name = fmt.Sprintf("codec %d", codec)
		}
		return nil, fmt.Errorf("%s compression is not supported", name)
	}
	return nil, errFormat
}

// A copy may overlap its own output, so extend the source as we go.
func copyMatch(dst []byte, pos, distance, length int) (int, error) {
	if distance <= 0 || distance > pos || length <= 0 || length > len(dst)-pos {
		return 0, errFormat
	}
	end := pos + length
	for pos < end {
		n := copy(dst[pos:end], dst[pos-distance:pos])
		distance += n
		pos += n
	}
	return pos, nil
}

// Parquet stores raw Snappy blocks (no stream framing).
func snappy(src []byte, size int) ([]byte, error) {
	n, k := binary.Uvarint(src)
	if k <= 0 || n != uint64(size) {
		return nil, errFormat
	}
	src = src[k:]
	dst := make([]byte, size)
	pos := 0
	for len(src) > 0 {
		tag := int(src[0])
		src = src[1:]
		length := 1 + (tag >> 2)
		var distance int
		switch tag & 3 {
		case 0:
			if length > 60 {
				width := length - 60
				if width > len(src) {
					return nil, errFormat
				}
				length = 1
				for i, b := range src[:width] {
					length += int(b) << (8 * i)
				}
				src = src[width:]
			}
			if length < 1 || length > len(src) || length > size-pos {
				return nil, errFormat
			}
			pos += copy(dst[pos:], src[:length])
			src = src[length:]
			continue
		case 1:
			if len(src) < 1 {
				return nil, errFormat
			}
			length = 4 + (tag>>2)&7
			distance = (tag&0xe0)<<3 | int(src[0])
			src = src[1:]
		case 2:
			if len(src) < 2 {
				return nil, errFormat
			}
			distance = int(binary.LittleEndian.Uint16(src))
			src = src[2:]
		case 3:
			if len(src) < 4 {
				return nil, errFormat
			}
			distance = int(binary.LittleEndian.Uint32(src))
			src = src[4:]
		}
		var err error
		pos, err = copyMatch(dst, pos, distance, length)
		if err != nil {
			return nil, err
		}
	}
	if pos != size {
		return nil, errFormat
	}
	return dst, nil
}

func lz4(src []byte, size int) ([]byte, error) {
	length := func(n int) (int, error) {
		if n == 15 {
			for {
				if len(src) == 0 || n > size {
					return 0, errFormat
				}
				x := int(src[0])
				src = src[1:]
				n += x
				if x != 255 {
					break
				}
			}
		}
		return n, nil
	}
	dst := make([]byte, size)
	pos := 0
	for len(src) > 0 {
		tag := int(src[0])
		src = src[1:]
		lit, err := length(tag >> 4)
		if err != nil || lit > len(src) || lit > size-pos {
			return nil, errFormat
		}
		pos += copy(dst[pos:], src[:lit])
		src = src[lit:]
		if len(src) == 0 {
			break
		}
		if len(src) < 2 {
			return nil, errFormat
		}
		distance := int(binary.LittleEndian.Uint16(src))
		src = src[2:]
		match, err := length(tag & 15)
		if err != nil {
			return nil, err
		}
		pos, err = copyMatch(dst, pos, distance, match+4)
		if err != nil {
			return nil, err
		}
	}
	if pos != size {
		return nil, errFormat
	}
	return dst, nil
}
