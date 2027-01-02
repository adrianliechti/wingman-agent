package server

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net/http"
	"path"
	"strings"
	"time"

	toolfs "github.com/adrianliechti/wingman-agent/pkg/harness/tool/fs"
	"golang.org/x/net/html"
)

type designSearch struct {
	Folders   []string `json:"folders"`
	Truncated bool     `json:"truncated,omitempty"`
}

// Only the Design start screen asks for this search. Keep it separate from
// text search, which reads entire files and builds a preview of every match.
func (s *Server) handleArtboards(w http.ResponseWriter, r *http.Request) {
	if s.searches.Add(1) > maxWorkspaceSearches {
		s.searches.Add(-1)
		http.Error(w, "too many searches", http.StatusTooManyRequests)
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 5*time.Second)
	defer cancel()
	result := findArtboards(ctx, s.Project.workspace.Files.FS())
	// The response is buffered. A slow reader needn't hold a search slot.
	s.searches.Add(-1)
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, result)
}

func isDesignPage(name string) bool {
	ext := path.Ext(name)
	return strings.EqualFold(ext, ".html") || strings.EqualFold(ext, ".htm")
}

func findArtboards(ctx context.Context, root fs.FS) designSearch {
	result := designSearch{Folders: []string{}}
	found := map[string]bool{}
	ignore := toolfs.NewGitignore(ctx, root)
	err := fs.WalkDir(root, ".", func(name string, entry fs.DirEntry, err error) error {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if err != nil || name == "." {
			return nil
		}
		base := entry.Name()
		if entry.IsDir() {
			if strings.HasPrefix(base, ".") || excludedDirs[base] {
				return fs.SkipDir
			}
			if ignored, _ := ignore.Ignored(name, true); ignored {
				return fs.SkipDir
			}
			return nil
		}
		if !entry.Type().IsRegular() || strings.HasPrefix(base, ".") || !isDesignPage(base) {
			return nil
		}
		folder := path.Dir(name)
		// Direct children of designs/ are already listed, including untagged
		// pages. Still descend into subfolders, which may have their own boards.
		if folder == "." || path.Dir(folder) == "designs" || found[folder] {
			return nil
		}
		if ignored, _ := ignore.Ignored(name, false); ignored {
			return nil
		}
		if info, err := entry.Info(); err == nil && info.Mode().IsRegular() && info.Size() <= resourceLimit && taggedPage(root, name) {
			found[folder] = true
			result.Folders = append(result.Folders, folder)
		}
		return nil
	})
	result.Truncated = err != nil
	return result
}

// Read only as far as the metadata. The tokenizer handles quoted attributes,
// comments, raw script text and tags spanning several lines.
func taggedPage(root fs.FS, name string) bool {
	file, err := root.Open(name)
	if err != nil {
		return false
	}
	defer file.Close()
	tokens := html.NewTokenizer(io.LimitReader(file, resourceLimit))
	templates := 0
	for {
		switch tokens.Next() {
		case html.ErrorToken:
			return false
		case html.EndTagToken:
			tag, _ := tokens.TagName()
			if string(tag) == "template" && templates > 0 {
				templates--
			} else if templates == 0 && string(tag) == "head" {
				return false
			}
		case html.StartTagToken, html.SelfClosingTagToken:
			tag, more := tokens.TagName()
			if string(tag) == "template" {
				templates++
			}
			if templates > 0 {
				continue
			}
			switch string(tag) {
			case "html", "head", "title", "base", "link", "script", "style", "noscript":
			case "meta":
				for more {
					var key, value []byte
					key, value, more = tokens.TagAttr()
					if string(key) == "name" {
						if bytes.EqualFold(value, []byte("artboard")) {
							return true
						}
						break
					}
				}
			default:
				return false // body, including an implicit one
			}
		}
	}
}

type designEntry struct {
	Name     string `json:"name"`
	Dir      bool   `json:"is_dir,omitempty"`
	Stamp    string `json:"stamp,omitempty"`
	Untagged bool   `json:"untagged,omitempty"`
}

// The canvas checks just the open folder and its asset directories. A stamp
// detects changes without reading or hashing each asset on every refresh.
// Edits still require the content hash from reading the actual source.
func (s *Server) handleDesignFiles(w http.ResponseWriter, r *http.Request) {
	var request struct {
		Path string `json:"path"`
		// In a mixed folder the client already knows which unchanged pages
		// are artboards. Only inspect new or changed HTML headers.
		Pages map[string]string `json:"pages"`
	}
	if json.NewDecoder(http.MaxBytesReader(w, r.Body, 4<<20)).Decode(&request) != nil ||
		request.Path == "." || !fs.ValidPath(request.Path) || strings.Contains(request.Path, `\`) {
		http.Error(w, "invalid design folder", http.StatusBadRequest)
		return
	}
	root := s.Project.workspace.Files.FS()
	entries, err := fs.ReadDir(root, request.Path)
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	result := []designEntry{}
	ignore := toolfs.NewGitignore(r.Context(), root)
	for _, entry := range entries {
		if r.Context().Err() != nil {
			return
		}
		name := entry.Name()
		if strings.HasPrefix(name, ".") || strings.EqualFold(name, "thumbs.db") {
			continue
		}
		if entry.IsDir() {
			if !excludedDirs[name] {
				result = append(result, designEntry{Name: name, Dir: true})
			}
			continue
		}
		if !entry.Type().IsRegular() {
			continue
		}
		info, err := entry.Info()
		if err != nil || !info.Mode().IsRegular() {
			continue
		}
		file := designEntry{Name: name, Stamp: fmt.Sprintf("%d:%d", info.ModTime().UnixNano(), info.Size())}
		if request.Pages != nil && isDesignPage(name) {
			full := path.Join(request.Path, name)
			if ignored, _ := ignore.Ignored(full, false); ignored {
				continue
			}
			if request.Pages[name] != file.Stamp && info.Size() <= resourceLimit {
				file.Untagged = !taggedPage(root, full)
			}
		}
		result = append(result, file)
	}
	system, err := fs.Stat(root, "DESIGN.md")
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, map[string]any{"entries": result, "system": err == nil && system.Mode().IsRegular()})
}
