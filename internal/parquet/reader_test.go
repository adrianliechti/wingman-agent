package parquet

import (
	"bytes"
	"encoding/binary"
	"encoding/json"
	"os"
	"slices"
	"testing"
)

// Synthetic DuckDB fixtures. pages.parquet has three Snappy row groups,
// dictionary indexes and nullable strings. types.parquet has gzip pages.
func fixture(t testing.TB, name string) []byte {
	t.Helper()
	b, err := os.ReadFile("testdata/" + name + ".parquet")
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func TestReadRows(t *testing.T) {
	for _, tc := range []struct {
		name  string
		start int64
		limit int
		want  string
	}{
		{"pages", 0, 1, `[["alpha",null,"2026-01-02 03:04:05"]]`},
		{"pages", 122879, 2, `[["middle","ok","2026-01-02 03:04:05"],["middle",null,"2026-01-02 03:04:05"]]`},
		{"pages", 336775, 256, `[["omega","ok","2026-01-02 03:04:05"]]`},
		{"pages", 336776, 256, `[]`},
		{"types", 0, 1, `[["0","true",null,"1234567890123456789","3.125","0","2026-04-05","2026-01-01 12:34:56.789","-98.12"]]`},
		{"types", 26, 5, `[["26","true","row 26","1234567890123456789","3.125","26","2026-04-05","2026-01-01 12:34:56.789","-98.12"]]`},
	} {
		b := fixture(t, tc.name)
		got, err := Read(t.Context(), bytes.NewReader(b), int64(len(b)), tc.start, tc.limit)
		if err != nil {
			t.Fatal(err)
		}
		rows, _ := json.Marshal(got.Rows)
		if got.Start != tc.start || got.Warning != "" || string(rows) != tc.want {
			t.Errorf("%s, start %d: %s, %s", tc.name, tc.start, rows, got.Warning)
		}
		if tc.name == "pages" && (got.RowCount != 336776 || !slices.Equal(got.Columns, []string{"marker", "state", "event_time"})) {
			t.Errorf("unexpected schema: %+v", got)
		}
	}
}

func TestDictionaryAndHybridLevels(t *testing.T) {
	// Four repeated 1s, then eight packed levels (least significant bit first).
	values, n, err := hybrid([]byte{8, 1, 3, 0b00110101}, 1, 7, 5)
	if err != nil || !slices.Equal(values, []int{0, 1, 1, 0, 0}) || n != 6 {
		t.Fatalf("%v %d %v", values, n, err)
	}
	b := make([]byte, 12)
	binary.LittleEndian.PutUint32(b[8:], 2440588)
	binary.LittleEndian.PutUint64(b, 3600*1e9)
	if got := (column{kind: 3}).format(b); got != "1970-01-01 01:00:00" {
		t.Fatalf("INT96: %s", got)
	}
}

func TestCompressedPages(t *testing.T) {
	for codec, b := range map[int64][]byte{
		1: {8, 4, 'a', 'b', 0x09, 2}, // two literals, then a six-byte overlapping copy
		7: {0x22, 'a', 'b', 2, 0},
	} {
		got, err := decompress(b, codec, 8)
		if err != nil || string(got) != "abababab" {
			t.Fatalf("%d: %q %v", codec, got, err)
		}
		if _, err := decompress(b[:len(b)-1], codec, 8); err == nil {
			t.Fatal("truncated copy accepted")
		}
	}
	if _, err := decompress(nil, 6, 32); err == nil {
		t.Fatal("unsupported codec accepted")
	}
}

func TestRejectInvalidParquet(t *testing.T) {
	for _, b := range [][]byte{nil, []byte("PAR1garbage!"), []byte("PAR1\xff\xff\xff\xffPAR1"), []byte("PAR1a\x01\x00\x00\x00PARE")} {
		if _, err := Read(t.Context(), bytes.NewReader(b), int64(len(b)), 0, 1); err == nil {
			t.Fatal("invalid input accepted")
		}
	}
}

func FuzzRead(f *testing.F) {
	f.Add(fixture(f, "pages"))
	f.Add(fixture(f, "types"))
	f.Fuzz(func(t *testing.T, b []byte) {
		if len(b) > 1<<20 {
			return
		}
		_, _ = Read(t.Context(), bytes.NewReader(b), int64(len(b)), 0, 3)
	})
}
