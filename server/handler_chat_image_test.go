package server

import (
	"bytes"
	"encoding/base64"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/adrianliechti/wingman-agent/pkg/fileuri"
	"github.com/adrianliechti/wingman-agent/pkg/harness/tool"
)

func TestChatImage(t *testing.T) {
	png, err := base64.StdEncoding.DecodeString("iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAQAAAC1HAwCAAAAC0lEQVR42mNk+A8AAQUBAScY42YAAAAASUVORK5CYII=")
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	write := func(name string, data []byte) string {
		path := filepath.Join(dir, name)
		if err := os.WriteFile(path, data, 0o600); err != nil {
			t.Fatal(err)
		}
		return filepath.ToSlash(path)
	}
	path := write("screen shot.png", png)
	uri := fileuri.FromPath(filepath.FromSlash(path))
	unlinked := write("another.png", png)
	fake := write("document.png", []byte("<html>not an image</html>"))
	oversize := write("huge.png", png)
	if err := os.Truncate(oversize, tool.MaxImageSourceBytes+1); err != nil {
		t.Fatal(err)
	}
	c := &sessionController{entries: []TranscriptEntry{
		{ID: "reply", Type: "assistant", Content: "| Preview |\n|---|\n| ![Image](<" + path + ">) |\n\n[Full size](" + uri + ")"},
		{ID: "user", Type: "user", Content: "![Image](" + uri + ")"},
		{ID: "other", Type: "assistant", Content: "Example: " + uri + " <" + uri + ">\n\n`![Image](" + uri + ")`"},
	}}
	read := func(id, src string) *httptest.ResponseRecorder {
		w := httptest.NewRecorder()
		handleChatImage(c, w, httptest.NewRequest("GET", "/image?entry="+id+"&src="+url.QueryEscape(src), nil))
		return w
	}
	for _, src := range []string{path, uri} {
		w := read("reply", src)
		if w.Code != http.StatusOK || w.Header().Get("Content-Type") != "image/png" || !bytes.Equal(w.Body.Bytes(), png) {
			t.Errorf("linked %q returned %d %q", src, w.Code, w.Body.String())
		}
	}
	for _, id := range []string{"user", "other", "missing"} {
		if w := read(id, uri); w.Code != http.StatusNotFound {
			t.Errorf("unexpected image access through %s: %d", id, w.Code)
		}
	}
	if w := read("reply", unlinked); w.Code != http.StatusNotFound {
		t.Errorf("unreferenced sibling returned %d", w.Code)
	}
	rejected := []string{fake, oversize, write("renamed.txt", png)}
	if runtime.GOOS != "windows" {
		link := filepath.Join(dir, "link.png")
		if err := os.Symlink(unlinked, link); err != nil {
			t.Fatal(err)
		}
		rejected = append(rejected, link)
	}
	for _, src := range rejected {
		c.entries[0].Content = "![Image](<" + src + ">)"
		if w := read("reply", src); w.Code != http.StatusNotFound {
			t.Errorf("invalid image %q returned %d", src, w.Code)
		}
	}
}

func TestTemporaryImagePath(t *testing.T) {
	temp := strings.TrimRight(filepath.ToSlash(os.TempDir()), "/")
	for _, path := range []string{
		"picture.png", "file://otherhost/tmp/image.png", "https://example.org/pic.png",
		temp + "-other/pic.png", temp + "/folder/%2E%2E/pic.png",
		temp + "/file%00.png", temp + "/file.svg", temp + "/bad%XX.png",
	} {
		if _, name := temporaryImagePath(path); name != "" {
			t.Errorf("unexpectedly resolved %q to %q", path, name)
		}
	}
	if runtime.GOOS == "darwin" {
		for _, path := range []string{"/tmp/wingman/example.png", "/private/tmp/wingman/example.png"} {
			if root, name := temporaryImagePath(path); filepath.Join(root, name) != path {
				t.Errorf("did not resolve %q", path)
			}
		}
	}
}
