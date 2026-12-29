package server

import (
	"io"
	"mime"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"strings"

	"github.com/adrianliechti/wingman-agent/pkg/harness/tool"
	"github.com/yuin/goldmark"
	"github.com/yuin/goldmark/ast"
	"github.com/yuin/goldmark/extension"
	"github.com/yuin/goldmark/text"
)

// Agents often put screenshots in a temporary directory outside the project.
// Only a destination in this chat's assistant Markdown can name such an image.
// Keep /content, file previews and the workspace filesystem project-relative.
func handleChatImage(c *sessionController, w http.ResponseWriter, r *http.Request) {
	query := r.URL.Query()
	src := query.Get("src")
	dir, name := temporaryImagePath(src)
	if name == "" || !linksImage(c.assistantMarkdown(query.Get("entry")), src) {
		http.NotFound(w, r)
		return
	}
	root, err := os.OpenRoot(dir)
	if err != nil {
		http.NotFound(w, r)
		return
	}
	defer root.Close()
	info, err := root.Lstat(name)
	if err != nil || !info.Mode().IsRegular() || info.Size() > tool.MaxImageSourceBytes {
		http.NotFound(w, r)
		return
	}
	f, err := root.Open(name)
	if err != nil {
		http.NotFound(w, r)
		return
	}
	defer f.Close()
	opened, err := f.Stat()
	if err != nil || !os.SameFile(info, opened) || opened.Size() > tool.MaxImageSourceBytes {
		http.NotFound(w, r)
		return
	}
	var head [512]byte
	n, err := f.ReadAt(head[:], 0)
	kind := tool.ImageMIME(head[:n])
	if (err != nil && err != io.EOF) || kind == "" {
		http.NotFound(w, r)
		return
	}
	w.Header().Set("Content-Type", kind)
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("Cross-Origin-Resource-Policy", "same-origin")
	w.Header().Set("Cache-Control", "private, no-store")
	w.Header().Set("Content-Disposition", mime.FormatMediaType("inline", map[string]string{"filename": info.Name()}))
	http.ServeContent(w, r, info.Name(), opened.ModTime(), io.NewSectionReader(f, 0, opened.Size()))
}

func (c *sessionController) assistantMarkdown(id string) string {
	c.mu.Lock()
	defer c.mu.Unlock()
	if i := c.index(id); i >= 0 && c.entries[i].Type == "assistant" {
		return c.entries[i].Content
	}
	return ""
}

// Check actual Markdown destinations, not quoted examples or plain text paths.
func linksImage(markdown, src string) bool {
	if markdown == "" || !strings.Contains(markdown, src) {
		return false
	}
	parser := goldmark.New(goldmark.WithExtensions(extension.Table)).Parser()
	doc := parser.Parse(text.NewReader([]byte(markdown)))
	found := false
	_ = ast.Walk(doc, func(node ast.Node, entering bool) (ast.WalkStatus, error) {
		if entering {
			switch link := node.(type) {
			case *ast.Image:
				found = string(link.Destination) == src
			case *ast.Link:
				found = string(link.Destination) == src
			}
		}
		if found {
			return ast.WalkStop, nil
		}
		return ast.WalkContinue, nil
	})
	return found
}

func temporaryImagePath(src string) (dir, name string) {
	raw, _, _ := strings.Cut(src, "#")
	raw, _, _ = strings.Cut(raw, "?")
	if strings.HasPrefix(strings.ToLower(raw), "file:/") {
		u, err := url.Parse(raw)
		if err != nil || u.User != nil || (u.Host != "" && !strings.EqualFold(u.Host, "localhost")) {
			return "", ""
		}
		raw = u.EscapedPath()
	}
	path, err := url.PathUnescape(raw)
	if err != nil || strings.ContainsRune(path, 0) {
		return "", ""
	}
	if runtime.GOOS == "windows" && strings.HasPrefix(path, "/") && len(path) > 3 && path[2] == ':' {
		path = path[1:]
	}
	path = filepath.FromSlash(path)
	if !filepath.IsAbs(path) || filepath.Clean(path) != path || strings.HasPrefix(filepath.ToSlash(path), "//") {
		return "", ""
	}
	switch strings.ToLower(filepath.Ext(path)) {
	case ".jpg", ".jpeg", ".png", ".gif", ".webp":
	default:
		return "", ""
	}
	roots := []string{os.TempDir()}
	if runtime.GOOS != "windows" {
		roots = append(roots, "/tmp")
	}
	if runtime.GOOS == "darwin" {
		// /tmp is a symlink, and Codex uses both spellings in replies.
		roots = append(roots, "/private/tmp", "/private"+os.TempDir())
	}
	for _, root := range roots {
		if rel, err := filepath.Rel(root, path); err == nil && filepath.IsLocal(rel) && rel != "." {
			return root, rel
		}
	}
	return "", ""
}
