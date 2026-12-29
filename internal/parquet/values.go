package parquet

import (
	"encoding/binary"
	"encoding/hex"
	"fmt"
	"math"
	"math/big"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"
)

type column struct {
	name     string
	kind     int64
	width    int
	optional bool
	logical  string
	scale    int
	unit     int64 // nanoseconds per unit
}

var physical = [...]string{"BOOLEAN", "INT32", "INT64", "INT96", "FLOAT", "DOUBLE", "BYTE_ARRAY", "FIXED_LEN_BYTE_ARRAY"}
var widths = [...]int{0, 4, 8, 12, 4, 8, 0, 0}

func parseColumn(s fields) (column, error) {
	c := column{name: s.text(4), kind: s.number(1), optional: s.number(3) == 1}
	if s[1] == nil || c.kind < 0 || c.kind >= int64(len(physical)) || len(c.name) > 4096 {
		return c, errFormat
	}
	c.width = widths[c.kind]
	if c.kind == 7 {
		if s.number(2) <= 0 || s.number(2) > maxPage {
			return c, errFormat
		}
		c.width = int(s.number(2))
	}
	l := s.object(10)
	switch {
	case l[1] != nil:
		c.logical = "STRING"
	case l[5] != nil:
		c.logical = "DECIMAL"
		c.scale = int(l.object(5).number(1))
	case l[6] != nil:
		c.logical = "DATE"
	case l[7] != nil || l[8] != nil:
		ts := l.object(8)
		c.logical = "TIMESTAMP"
		if ts == nil {
			ts = l.object(7)
			c.logical = "TIME"
		}
		unit := ts.object(2)
		switch {
		case unit[1] != nil:
			c.unit = 1e6
		case unit[2] != nil:
			c.unit = 1e3
		case unit[3] != nil:
			c.unit = 1
		default:
			return c, errFormat
		}
	case l[10] != nil && l.object(10)[2] == false:
		c.logical = "UINT" + strconv.FormatInt(l.object(10).number(1), 10)
	case l[14] != nil:
		c.logical = "UUID"
	case s[6] != nil:
		switch t := s.number(6); t {
		case 0:
			c.logical = "STRING"
		case 5:
			c.logical = "DECIMAL"
			c.scale = int(s.number(7))
		case 6:
			c.logical = "DATE"
		case 7, 8, 9, 10:
			c.unit = 1e6
			if t == 8 || t == 10 {
				c.unit = 1e3
			}
			c.logical = "TIME"
			if t >= 9 {
				c.logical = "TIMESTAMP"
			}
		case 11, 12, 13, 14:
			c.logical = fmt.Sprintf("UINT%d", 8<<(t-11))
		}
	}
	if c.scale < 0 || c.scale > 128 {
		return c, errFormat
	}
	if c.logical == "" {
		c.logical = physical[c.kind]
	}
	return c, nil
}

const timestampLayout = "2006-01-02 15:04:05.999999999"

func (c column) integer(v int64) string {
	switch c.logical {
	case "DATE":
		if v >= math.MinInt32 && v <= math.MaxInt32 {
			return time.Unix(v*86400, 0).UTC().Format("2006-01-02")
		}
	case "TIMESTAMP", "TIME":
		const second = 1_000_000_000
		base := int64(second) / c.unit
		t := time.Unix(v/base, v%base*c.unit).UTC()
		if c.logical == "TIME" {
			return t.Format("15:04:05.999999999")
		}
		return t.Format(timestampLayout)
	case "UINT8", "UINT16", "UINT32":
		return strconv.FormatUint(uint64(uint32(v)), 10)
	case "UINT64":
		return strconv.FormatUint(uint64(v), 10)
	case "DECIMAL":
		return c.decimal(strconv.FormatInt(v, 10))
	}
	return strconv.FormatInt(v, 10)
}
func (c column) decimal(digits string) string {
	if c.scale == 0 {
		return digits
	}
	sign := ""
	if strings.HasPrefix(digits, "-") {
		sign = "-"
		digits = digits[1:]
	}
	if len(digits) <= c.scale {
		digits = strings.Repeat("0", c.scale+1-len(digits)) + digits
	}
	i := len(digits) - c.scale
	return sign + digits[:i] + "." + digits[i:]
}

func (c column) format(b []byte) string {
	le := binary.LittleEndian
	switch c.kind {
	case 1:
		return c.integer(int64(int32(le.Uint32(b))))
	case 2:
		return c.integer(int64(le.Uint64(b)))
	case 3:
		// INT96 timestamps use the Julian day number and nanoseconds of day.
		days := int64(le.Uint32(b[8:])) - 2440588
		return time.Unix(days*86400, int64(le.Uint64(b))).UTC().Format(timestampLayout)
	case 4:
		return strconv.FormatFloat(float64(math.Float32frombits(le.Uint32(b))), 'g', -1, 32)
	case 5:
		return strconv.FormatFloat(math.Float64frombits(le.Uint64(b)), 'g', -1, 64)
	}
	switch c.logical {
	case "DECIMAL":
		if len(b) > 0 && len(b) <= 64 {
			n := new(big.Int).SetBytes(b)
			if b[0]&128 != 0 {
				n.Sub(n, new(big.Int).Lsh(big.NewInt(1), uint(len(b)*8)))
			}
			return c.decimal(n.String())
		}
	case "UUID":
		if len(b) == 16 {
			return fmt.Sprintf("%x-%x-%x-%x-%x", b[:4], b[4:6], b[6:8], b[8:10], b[10:])
		}
	}
	suffix := ""
	if len(b) > 4096 {
		b = b[:4096]
		for len(b) > 4093 && !utf8.Valid(b) {
			b = b[:len(b)-1]
		}
		suffix = "…"
	}
	if utf8.Valid(b) && !strings.ContainsRune(string(b), '\x00') {
		return string(b) + suffix
	}
	return "0x" + hex.EncodeToString(b) + suffix
}

// Index a variable-width dictionary only once. Fixed-width values are
// directly addressable, even for the last row of a very large page.
type plain struct {
	column
	data    []byte
	count   int
	offsets []int
}

func (p *plain) at(i int) (string, error) {
	if i < 0 || i >= p.count {
		return "", errFormat
	}
	if p.kind == 0 {
		if i/8 >= len(p.data) {
			return "", errFormat
		}
		return strconv.FormatBool((p.data[i/8]>>(i%8))&1 != 0), nil
	}
	if p.kind == 6 {
		if p.offsets == nil {
			p.offsets = []int{0}
		}
		for len(p.offsets) <= i+1 {
			off := p.offsets[len(p.offsets)-1]
			if len(p.data)-off < 4 {
				return "", errFormat
			}
			n := int(binary.LittleEndian.Uint32(p.data[off:]))
			if n < 0 || n > len(p.data)-off-4 {
				return "", errFormat
			}
			p.offsets = append(p.offsets, off+4+n)
		}
		return p.format(p.data[p.offsets[i]+4 : p.offsets[i+1]]), nil
	}
	if p.width <= 0 || i >= len(p.data)/p.width {
		return "", errFormat
	}
	return p.format(p.data[i*p.width : (i+1)*p.width]), nil
}
