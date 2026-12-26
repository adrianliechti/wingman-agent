package fs

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"fmt"
	"io/fs"
	pathpkg "path"
	"path/filepath"
	"strings"

	"github.com/adrianliechti/wingman-agent/pkg/harness/tool"
	"github.com/go-git/go-git/v6/plumbing/format/gitignore"
)

const (
	DefaultMaxBytes = tool.MaxInlineResultBytes

	MaxReadFileBytes = 10 * 1024 * 1024
	MaxEditFileBytes = 10 * 1024 * 1024
)

func detectLineEnding(content string) string {
	if strings.Contains(content, "\r\n") {
		return "\r\n"
	}
	if strings.Contains(content, "\r") && !strings.Contains(content, "\n") {
		return "\r"
	}
	return "\n"
}

func normalizeToLF(text string) string {
	text = strings.ReplaceAll(text, "\r\n", "\n")
	text = strings.ReplaceAll(text, "\r", "\n")

	return text
}

func restoreLineEndings(text, ending string) string {
	if ending != "\n" {
		return strings.ReplaceAll(text, "\n", ending)
	}

	return text
}

func stripBom(content string) (bom string, text string) {
	if strings.HasPrefix(content, "\uFEFF") {
		return "\uFEFF", content[len("\uFEFF"):]
	}

	return "", content
}

var vcsDirs = map[string]bool{
	".git": true,
	".svn": true,
	".hg":  true,
	".bzr": true,
	".jj":  true,
	".sl":  true,
}

// binarySniffLen bounds how many leading bytes are inspected when classifying
// a file as binary.
const binarySniffLen = 8000

// isBinaryContent reports whether data looks like binary (non-text) content.
// It uses the same NUL-byte heuristic as git and grep: a NUL within the first
// several KB reliably marks binary content, while text files — including UTF-8
// sources, SVG, JSON, and extension-less docs — never contain one.
func isBinaryContent(data []byte) bool {
	if len(data) > binarySniffLen {
		data = data[:binarySniffLen]
	}
	return bytes.IndexByte(data, 0) >= 0
}

func relPathSlash(base, target string) string {
	rel, err := filepath.Rel(filepath.FromSlash(base), filepath.FromSlash(target))

	if err != nil {
		return target
	}

	return filepath.ToSlash(rel)
}

func relPathFromBase(base, path string) string {
	if base == "." {
		return path
	}

	return relPathSlash(base, path)
}

func pathDomain(fsPath string) []string {
	if fsPath == "" || fsPath == "." {
		return nil
	}

	return strings.Split(fsPath, "/")
}

func loadGitignore(ctx context.Context, fsys fs.FS, domain []string) ([]gitignore.Pattern, error) {
	gitignorePath := ".gitignore"

	if len(domain) > 0 {
		gitignorePath = pathpkg.Join(append(domain, ".gitignore")...)
	}
	return ReadIgnoreFile(ctx, fsys, gitignorePath, domain)
}

// ReadIgnoreFile reads Git-style patterns relative to the given directory.
// A missing file contributes no rules.
func ReadIgnoreFile(ctx context.Context, fsys fs.FS, gitignorePath string, domain []string) ([]gitignore.Pattern, error) {
	info, err := fs.Stat(fsys, gitignorePath)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	if !info.Mode().IsRegular() {
		return nil, fmt.Errorf("ignore file %s is not a regular file", gitignorePath)
	}
	f, err := fsys.Open(gitignorePath)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	content, err := readContent(ctx, f, MaxScanBufSize)
	if err != nil {
		return nil, err
	}
	if len(content) > MaxScanBufSize {
		return nil, fmt.Errorf("ignore file %s exceeds %d byte limit", gitignorePath, MaxScanBufSize)
	}

	var patterns []gitignore.Pattern
	scanner := bufio.NewScanner(bytes.NewReader(content))
	scanner.Buffer(make([]byte, 0, DefaultScanBufSize), MaxScanBufSize+1)

	for scanner.Scan() {
		line := scanner.Text()
		trimmed := strings.TrimSpace(line)

		if trimmed == "" || strings.HasPrefix(line, "#") {
			continue
		}

		patterns = append(patterns, gitignore.ParsePattern(line, domain))
	}

	return patterns, scanner.Err()
}
