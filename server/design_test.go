package server

import (
	"context"
	"encoding/json"
	"io/fs"
	"net/http"
	"slices"
	"strings"
	"testing"
	"testing/fstest"
)

// Record actual file I/O, so changes to the walker cannot silently turn the
// discovery pass back into a full-text search.
type designTestFS struct {
	fs.FS
	pages []string
	bytes int
}

type designTestFile struct {
	fs.File
	root *designTestFS
}

func (root *designTestFS) Open(name string) (fs.File, error) {
	f, err := root.FS.Open(name)
	if err != nil || !isDesignPage(name) {
		return f, err
	}
	root.pages = append(root.pages, name)
	return &designTestFile{f, root}, nil
}

func (f *designTestFile) Read(p []byte) (int, error) {
	n, err := f.File.Read(p)
	f.root.bytes += n
	return n, err
}

func TestFindArtboardsReadsOnlyVisiblePageHeaders(t *testing.T) {
	tag := &fstest.MapFile{Data: []byte("<html><head><META content='width=800'\n NAME=Artboard>")}
	files := fstest.MapFS{
		".gitignore":                        {Data: []byte("generated/\n")},
		"docs/.gitignore":                   {Data: []byte("skip.html\n")},
		"docs/a.html":                       {Data: []byte("<head><title>Notes</title></head><body>" + strings.Repeat("artboard", 200_000))},
		"docs/skip.html":                    tag,
		"docs/web.HTM":                      tag,
		"docs/z.html":                       tag,
		"docs/z/child.HTML":                 tag,
		"designs/demo/regular.html":         tag,
		"designs/demo/nested/one.html":      tag,
		"designs/demo/nested/two.html":      tag,
		"index.html":                        tag,
		"generated/index.html":              tag,
		".worktrees/old/index.html":         tag,
		"private/.hidden.html":              tag,
		"private/link.html":                 {Mode: fs.ModeSymlink, Data: []byte("../docs/web.HTM")},
		"site/node_modules/demo/index.html": tag,
		"build/index.html":                  tag,
		"src/docs.txt":                      tag,
	}
	root := &designTestFS{FS: files}
	found := findArtboards(t.Context(), root)
	if found.Truncated || !slices.Equal(found.Folders, []string{"designs/demo/nested", "docs", "docs/z"}) {
		t.Fatalf("unexpected results: %+v", found)
	}
	if !slices.Equal(root.pages, []string{"designs/demo/nested/one.html", "docs/a.html", "docs/web.HTM", "docs/z/child.HTML"}) || root.bytes > 16<<10 {
		t.Fatalf("read %v, %d bytes", root.pages, root.bytes)
	}

	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	root.pages = nil
	if found := findArtboards(ctx, root); !found.Truncated || len(root.pages) > 0 {
		t.Errorf("cancelled scan returned %+v and read %v", found, root.pages)
	}
}

func TestArtboardMetadata(t *testing.T) {
	for _, test := range []struct {
		html string
		want bool
	}{
		{`<meta name='artboard'>`, true},
		{`<!doctype html><head><meta name=viewport><meta name="artboard" /></head>`, true},
		{`<template><meta name="artboard"></template><meta name="artboard">`, true},
		{`<input name="artboard">`, false},
		{`<!-- <meta name="artboard"> -->`, false},
		{`<script>const tag = '<meta name="artboard">'</script>`, false},
		{`<template><meta name="artboard"></template>`, false},
		{`<body><meta name="artboard">`, false},
		{`<meta data-name="artboard">`, false},
		{`<meta name="artboard-old">`, false},
		{`<meta name="other" name="artboard">`, false},
	} {
		root := fstest.MapFS{"page.html": {Data: []byte(test.html)}}
		if got := taggedPage(root, "page.html"); got != test.want {
			t.Errorf("taggedPage(%q) = %v, want %v", test.html, got, test.want)
		}
	}
}

func TestDesignFilesCheckOnlyChangedPages(t *testing.T) {
	app, root := newWorkspaceTestApp(t, map[string]string{"DESIGN.md": "Colors"})
	for name, contents := range map[string]string{
		"docs/page.html":         `<meta name="artboard">`,
		"docs/notes.html":        "<p>Notes</p>",
		"docs/.gitignore":        "ignore.html",
		"docs/ignore.html":       `<meta name="artboard">`,
		"docs/image.jpg":         "image",
		"docs/data/file.csv":     "a,b",
		"docs/node_modules/a.js": "ignored",
	} {
		reviewWorkspaceResourceWrite(t, root, name, contents)
	}
	rec := workspaceAPI(t, app, http.MethodGet, "/api/workspace/artboards", "")
	var found designSearch
	if rec.Code != http.StatusOK || json.Unmarshal(rec.Body.Bytes(), &found) != nil || !slices.Equal(found.Folders, []string{"docs"}) {
		t.Fatalf("artboards: %d %s", rec.Code, rec.Body)
	}
	const route = "/api/workspace/design-files"
	check := func(pages map[string]string) map[string]designEntry {
		t.Helper()
		body, _ := json.Marshal(map[string]any{"path": "docs", "pages": pages})
		rec := workspaceAPI(t, app, http.MethodPost, route, string(body))
		var files struct {
			System  bool
			Entries []designEntry
		}
		if rec.Code != http.StatusOK || json.Unmarshal(rec.Body.Bytes(), &files) != nil || !files.System || len(files.Entries) != 4 {
			t.Fatalf("design-files: %d %s", rec.Code, rec.Body)
		}
		byName := map[string]designEntry{}
		for _, entry := range files.Entries {
			byName[entry.Name] = entry
		}
		return byName
	}
	first := check(map[string]string{})
	if first["page.html"].Untagged || !first["notes.html"].Untagged || !first["data"].Dir || first["image.jpg"].Stamp == "" {
		t.Fatalf("initial entries: %v", first)
	}
	known := map[string]string{"page.html": first["page.html"].Stamp, "notes.html": first["notes.html"].Stamp}
	if next := check(known); next["notes.html"].Untagged || next["page.html"].Stamp != known["page.html"] {
		t.Fatalf("rechecked unchanged pages: %v", next)
	}
	reviewWorkspaceResourceWrite(t, root, "docs/page.html", "<p>Now ordinary HTML</p>")
	if next := check(known); !next["page.html"].Untagged || next["page.html"].Stamp == known["page.html"] {
		t.Fatalf("missed page change: %v", next)
	}
	for _, body := range []string{`{}`, `{"path":"."}`, `{"path":"/docs"}`, `{"path":"../docs"}`, `{"path":"docs\\.."}`} {
		if rec := workspaceAPI(t, app, http.MethodPost, route, body); rec.Code != http.StatusBadRequest {
			t.Errorf("%s: status %d", body, rec.Code)
		}
	}
}
