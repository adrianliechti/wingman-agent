package fs

import (
	"strings"
	"testing"
)

func BenchmarkEditMatch(b *testing.B) {
	body := strings.Repeat("const value = data.Default\n", 8192)
	for _, tc := range []struct {
		name, old, target string
		all               bool
	}{
		{"exact", "uniqueValue", "uniqueValue", false},
		{"quotes", `say "hello"`, "say “hello”", true},
		{"typography", "before-after", "before—after", true},
		{"ambiguous", "value", "value", false},
		{"missing", "nonexistent variable", "unrelated value", false},
	} {
		b.Run(tc.name, func(b *testing.B) {
			content := body + tc.target + "\n" + body
			op := editOp{oldText: tc.old, newText: "updated", replaceAll: tc.all}
			b.ReportAllocs()
			for b.Loop() {
				_, err := applyEditOp(content, op, "main.go")
				if (err != nil) != (tc.name == "missing" || tc.name == "ambiguous") {
					b.Fatalf("unexpected result for %s: %v", tc.name, err)
				}
			}
		})
	}
}
