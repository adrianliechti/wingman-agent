package acp

import (
	"fmt"
	"math/rand/v2"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"testing"
)

func TestReplacementDiffIsALineLevelGitPatch(t *testing.T) {
	oldText := "{\n  \"debug\": false\n}\n"
	got := FileReplacement{Path: "/work/src/config.json", OldText: &oldText, NewText: "{\n  \"debug\": true\n}\n"}.Diff()
	want := "diff --git /work/src/config.json /work/src/config.json\n" +
		"--- /work/src/config.json\n" +
		"+++ /work/src/config.json\n" +
		"@@ -1,3 +1,3 @@\n" +
		" {\n" +
		"-  \"debug\": false\n" +
		"+  \"debug\": true\n" +
		" }\n"
	if got.Patch == nil || got.Patch.Format != DiffPatchFormatGitPatch || got.Patch.Text != want {
		t.Fatalf("patch = %+v, want text:\n%s", got.Patch, want)
	}
	if len(got.Changes) != 1 || got.Changes[0].Operation != DiffOperationModify || got.Changes[0].Path != "/work/src/config.json" ||
		got.Changes[0].FileType == nil || *got.Changes[0].FileType != DiffFileTypeText {
		t.Fatalf("changes = %+v", got.Changes)
	}
}

func TestReplacementDiffKeepsDistantChangesInSeparateHunks(t *testing.T) {
	var oldLines []string
	for i := 1; i <= 40; i++ {
		oldLines = append(oldLines, fmt.Sprintf("line %d", i))
	}
	newLines := append([]string(nil), oldLines...)
	newLines[4] = "changed 5"
	newLines[29] = "changed 30"
	oldText, newText := strings.Join(oldLines, "\n")+"\n", strings.Join(newLines, "\n")+"\n"

	patch := FileReplacement{Path: "/work/a.txt", OldText: &oldText, NewText: newText}.Diff().Patch.Text
	want := "diff --git /work/a.txt /work/a.txt\n--- /work/a.txt\n+++ /work/a.txt\n" +
		"@@ -2,7 +2,7 @@\n line 2\n line 3\n line 4\n-line 5\n+changed 5\n line 6\n line 7\n line 8\n" +
		"@@ -27,7 +27,7 @@\n line 27\n line 28\n line 29\n-line 30\n+changed 30\n line 31\n line 32\n line 33\n"
	if patch != want {
		t.Fatalf("patch:\n%s\nwant:\n%s", patch, want)
	}

	// Changes whose context meets are one hunk.
	newLines = append([]string(nil), oldLines...)
	newLines[4] = "changed 5"
	newLines[11] = "changed 12"
	newText = strings.Join(newLines, "\n") + "\n"
	patch = FileReplacement{Path: "/work/a.txt", OldText: &oldText, NewText: newText}.Diff().Patch.Text
	if strings.Count(patch, "\n@@ ") != 1 || !strings.Contains(patch, "\n@@ -2,14 +2,14 @@\n") {
		t.Fatalf("nearby changes were not merged:\n%s", patch)
	}
}

func TestReplacementDiffOperations(t *testing.T) {
	text := "one\ntwo\n"
	empty := ""
	for _, tt := range []struct {
		name        string
		replacement FileReplacement
		operation   DiffOperation
		patch       string
	}{
		{
			name:        "add",
			replacement: FileReplacement{Path: "/work/new.txt", NewText: text},
			operation:   DiffOperationAdd,
			patch:       "diff --git /work/new.txt /work/new.txt\nnew file mode 100644\n--- /dev/null\n+++ /work/new.txt\n@@ -0,0 +1,2 @@\n+one\n+two\n",
		},
		{
			name:        "delete",
			replacement: FileReplacement{Path: "/work/old.txt", OldText: &text, NewText: "ignored", Delete: true},
			operation:   DiffOperationDelete,
			patch:       "diff --git /work/old.txt /work/old.txt\ndeleted file mode 100644\n--- /work/old.txt\n+++ /dev/null\n@@ -1,2 +0,0 @@\n-one\n-two\n",
		},
		{
			name:        "fill an empty file",
			replacement: FileReplacement{Path: "/work/empty.txt", OldText: &empty, NewText: "one"},
			operation:   DiffOperationModify,
			patch:       "diff --git /work/empty.txt /work/empty.txt\n--- /work/empty.txt\n+++ /work/empty.txt\n@@ -0,0 +1,1 @@\n+one\n\\ No newline at end of file\n",
		},
		{
			name:        "add a final newline",
			replacement: FileReplacement{Path: "/work/eol.txt", OldText: new("one\ntwo"), NewText: text},
			operation:   DiffOperationModify,
			patch:       "diff --git /work/eol.txt /work/eol.txt\n--- /work/eol.txt\n+++ /work/eol.txt\n@@ -1,2 +1,2 @@\n one\n-two\n\\ No newline at end of file\n+two\n",
		},
		{
			name:        "unchanged",
			replacement: FileReplacement{Path: "/work/same.txt", OldText: &text, NewText: text},
			operation:   DiffOperationModify,
		},
		{
			name:        "new empty file",
			replacement: FileReplacement{Path: "/work/touch.txt"},
			operation:   DiffOperationAdd,
		},
		{
			name:        "quoted path",
			replacement: FileReplacement{Path: "/work/my dir/café \"x\".txt", NewText: "one\n"},
			operation:   DiffOperationAdd,
			patch: "diff --git \"/work/my dir/caf\\303\\251 \\\"x\\\".txt\" \"/work/my dir/caf\\303\\251 \\\"x\\\".txt\"\nnew file mode 100644\n" +
				"--- /dev/null\n+++ \"/work/my dir/caf\\303\\251 \\\"x\\\".txt\"\n@@ -0,0 +1,1 @@\n+one\n",
		},
	} {
		t.Run(tt.name, func(t *testing.T) {
			got := tt.replacement.Diff()
			if len(got.Changes) != 1 || got.Changes[0].Operation != tt.operation || got.Changes[0].Path != tt.replacement.Path {
				t.Fatalf("changes = %+v", got.Changes)
			}
			if tt.patch == "" {
				if got.Patch != nil {
					t.Fatalf("patch = %q, want none", got.Patch.Text)
				}
				return
			}
			if got.Patch == nil || got.Patch.Text != tt.patch {
				t.Fatalf("patch = %+v, want:\n%s", got.Patch, tt.patch)
			}
		})
	}
}

// TestReplacementPatchRebuildsTheNewText applies generated patches with an
// independent reader of the unified format.
func TestReplacementPatchRebuildsTheNewText(t *testing.T) {
	random := rand.New(rand.NewPCG(1, 2))
	text := func() string {
		var b strings.Builder
		lines := random.IntN(60)
		for i := range lines {
			fmt.Fprintf(&b, "%c", 'a'+rune(random.IntN(6)))
			if i < lines-1 || random.IntN(4) > 0 {
				b.WriteString("\n")
			}
		}
		return b.String()
	}
	mutate := func(s string) string {
		lines := strings.SplitAfter(s, "\n")
		for range 1 + random.IntN(4) {
			at := random.IntN(len(lines) + 1)
			switch random.IntN(3) {
			case 0:
				lines = append(lines[:at:at], append([]string{fmt.Sprintf("new %d\n", random.IntN(100))}, lines[at:]...)...)
			case 1:
				if at < len(lines) {
					lines = append(lines[:at:at], lines[at+1:]...)
				}
			default:
				if at < len(lines) {
					lines[at] = "edited\n"
				}
			}
		}
		return strings.Join(lines, "")
	}
	for i := range 2000 {
		oldText := text()
		newText := mutate(oldText)
		if i%5 == 0 {
			newText = text()
		}
		if oldText == newText {
			continue
		}
		patch := replacementPatch("/work/f.txt", DiffOperationModify, oldText, newText)
		got, err := applyUnifiedPatch(oldText, patch)
		if err != nil {
			t.Fatalf("case %d: %v\nold: %q\nnew: %q\npatch:\n%s", i, err, oldText, newText, patch)
		}
		if got != newText {
			t.Fatalf("case %d: applied = %q, want %q\nold: %q\npatch:\n%s", i, got, newText, oldText, patch)
		}
	}
}

func TestReplacementPatchOfManyLinesIsStillAPatch(t *testing.T) {
	var oldText, newText strings.Builder
	for i := range patchMaxLines/2 + 10 {
		fmt.Fprintf(&oldText, "old %d\n", i)
		fmt.Fprintf(&newText, "new %d\n", i)
	}
	patch := replacementPatch("/work/big.txt", DiffOperationModify, oldText.String(), newText.String())
	got, err := applyUnifiedPatch(oldText.String(), patch)
	if err != nil {
		t.Fatal(err)
	}
	if got != newText.String() {
		t.Fatal("patch of a large file does not rebuild the new text")
	}
}

func TestReplacementPatchAppliesWithGit(t *testing.T) {
	git, err := exec.LookPath("git")
	if err != nil {
		t.Skip("git is not installed")
	}
	dir := t.TempDir()
	if resolved, err := filepath.EvalSymlinks(dir); err == nil {
		dir = resolved
	}
	apply := func(t *testing.T, patch string) {
		t.Helper()
		cmd := exec.Command(git, "-c", "core.autocrlf=false", "apply", "-p0", "--unsafe-paths", "-")
		cmd.Dir = dir
		cmd.Stdin = strings.NewReader(patch)
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git apply: %v\n%s\npatch:\n%s", err, out, patch)
		}
	}
	read := func(t *testing.T, path string) string {
		t.Helper()
		data, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		return string(data)
	}

	path := filepath.Join(dir, "my notes", "café.txt")
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	first := "alpha\nbeta\ngamma\ndelta\nepsilon\nzeta\neta\ntheta\niota\nkappa\nlambda\nmu"
	apply(t, FileReplacement{Path: path, NewText: first}.Diff().Patch.Text)
	if got := read(t, path); got != first {
		t.Fatalf("added file = %q", got)
	}

	second := "alpha\nBETA\ngamma\ndelta\nepsilon\nzeta\neta\ntheta\niota\nkappa\nlambda\nmu\nnu\n"
	apply(t, FileReplacement{Path: path, OldText: &first, NewText: second}.Diff().Patch.Text)
	if got := read(t, path); got != second {
		t.Fatalf("modified file = %q", got)
	}

	apply(t, FileReplacement{Path: path, OldText: &second, Delete: true}.Diff().Patch.Text)
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Fatalf("deleted file still exists: %v", err)
	}
}

var hunkHeader = regexp.MustCompile(`^@@ -(\d+),(\d+) \+(\d+),(\d+) @@$`)

// applyUnifiedPatch applies the hunks of a one-file patch to text. It checks
// every context and removed line and the counts of each hunk header.
func applyUnifiedPatch(text, patch string) (string, error) {
	oldLines := patchLines(text)
	var out []string
	cursor := 0
	lines := strings.Split(strings.TrimSuffix(patch, "\n"), "\n")
	i := 0
	for i < len(lines) && !strings.HasPrefix(lines[i], "@@ ") {
		i++
	}
	for i < len(lines) {
		m := hunkHeader.FindStringSubmatch(lines[i])
		if m == nil {
			return "", fmt.Errorf("line %d: not a hunk header: %q", i+1, lines[i])
		}
		oldStart, _ := strconv.Atoi(m[1])
		oldCount, _ := strconv.Atoi(m[2])
		newStart, _ := strconv.Atoi(m[3])
		newCount, _ := strconv.Atoi(m[4])
		from := oldStart - 1
		if oldCount == 0 {
			from = oldStart
		}
		if from < cursor || from > len(oldLines) {
			return "", fmt.Errorf("hunk at old line %d overlaps or is out of range", oldStart)
		}
		out = append(out, oldLines[cursor:from]...)
		cursor = from
		wantNewStart := len(out) + 1
		if newCount == 0 {
			wantNewStart = len(out)
		}
		if newStart != wantNewStart {
			return "", fmt.Errorf("hunk new start = %d, want %d", newStart, wantNewStart)
		}
		i++
		seenOld, seenNew := 0, 0
		for i < len(lines) && !strings.HasPrefix(lines[i], "@@ ") {
			line := lines[i]
			if line == "" {
				return "", fmt.Errorf("line %d: empty patch line", i+1)
			}
			body := line[1:] + "\n"
			if i+1 < len(lines) && lines[i+1] == `\ No newline at end of file` {
				body = line[1:]
				i++
			}
			switch line[0] {
			case ' ', '-':
				if cursor >= len(oldLines) || oldLines[cursor] != body {
					return "", fmt.Errorf("line %d: %q does not match old line %d", i+1, line, cursor+1)
				}
				cursor++
				seenOld++
				if line[0] == ' ' {
					out = append(out, body)
					seenNew++
				}
			case '+':
				out = append(out, body)
				seenNew++
			default:
				return "", fmt.Errorf("line %d: unexpected %q", i+1, line)
			}
			i++
		}
		if seenOld != oldCount || seenNew != newCount {
			return "", fmt.Errorf("hunk -%d,%d +%d,%d has %d old and %d new lines", oldStart, oldCount, newStart, newCount, seenOld, seenNew)
		}
	}
	out = append(out, oldLines[cursor:]...)
	return strings.Join(out, ""), nil
}
