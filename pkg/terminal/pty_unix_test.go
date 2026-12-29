//go:build !windows

package terminal

import (
	"io"
	"strings"
	"testing"
)

func TestPTYHasPixels(t *testing.T) {
	size := winsize(100, 40)
	if size.Cols != 100 || size.Rows != 40 || size.X != 1500 || size.Y != 1320 {
		t.Errorf("size: %+v", size)
	}
	if size := winsize(10_000, 10_000); size.X != 65535 || size.Y != 65535 {
		t.Errorf("a huge size: %+v", size)
	}

	p, err := startPTY(CommandSpec{Path: "/bin/sh", Args: []string{"-c", "stty size"}, Dir: t.TempDir()}, 100, 40)
	if err != nil {
		t.Fatal(err)
	}
	defer p.Close()
	out, _ := io.ReadAll(p) // ends with an error on Linux
	if !strings.Contains(string(out), "40 100") {
		t.Errorf("stty: %q", out)
	}
}
