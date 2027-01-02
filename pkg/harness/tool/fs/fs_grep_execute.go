package fs

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	pathpkg "path"
	"path/filepath"
	"strings"

	"github.com/adrianliechti/wingman-agent/pkg/harness/tool"
	"github.com/adrianliechti/wingman-agent/pkg/vfs"
)

var errGrepPageFull = errors.New("grep page complete")

func executeGrep(ctx context.Context, root *vfs.Root, cfg *grepArgs, allowedReadRoots []string) (tool.Result, error) {
	target, err := resolveSearchTarget(cfg.searchPath, root.Name(), root, allowedReadRoots, "search")
	if err != nil {
		return tool.Result{}, err
	}
	defer target.Close()
	info, err := target.Root.Stat(target.SearchDirFS)
	if err != nil {
		return tool.Result{}, fmt.Errorf("stat path %q: %w", cfg.searchPath, err)
	}
	if !info.IsDir() && !info.Mode().IsRegular() {
		return tool.Result{}, fmt.Errorf("path is not a regular file: %s", cfg.searchPath)
	}
	accepts := func(path, relative string) bool {
		if target.reportFile != "" {
			path, relative = target.reportFile, pathpkg.Base(filepath.ToSlash(target.reportFile))
		}
		return matchesGrepGlobs(cfg.globPatterns, path, relative) && (cfg.typeFilter == "" || matchesType(path, cfg.typeFilter))
	}
	if !info.IsDir() && !accepts(target.SearchDirFS, pathpkg.Base(target.SearchDirFS)) {
		return tool.Text("No matches found"), nil
	}
	fsys := guardedSearchFS{target.Root, target.credentials}
	page := &searchPage{skip: cfg.resultOffset, limit: cfg.effectiveLimit}
	var files globResults
	retain := page.retainFiles()
	totalOccurrences := 0
	visit := func(path, relative string, d fs.DirEntry) error {
		if err := ctx.Err(); err != nil {
			return err
		}
		if !accepts(path, relative) {
			return nil
		}
		display := target.ReportPath(path)
		switch cfg.outputMode {
		case "files_with_matches":
			matched, err := fileHasMatch(ctx, fsys, path, cfg.re, cfg.multiline)
			if err != nil {
				return fmt.Errorf("search %s: %w", display, err)
			}
			if matched {
				info, err := d.Info()
				if err != nil {
					return err
				}
				files.keep(globFile{path: display, modTime: info.ModTime()}, retain)
			}
		case "count":
			count, err := countFileMatches(ctx, fsys, path, cfg.re, cfg.multiline)
			if err != nil {
				return fmt.Errorf("search %s: %w", display, err)
			}
			if count > 0 {
				before := len(page.entries)
				if !page.add(fmt.Sprintf("%s:%d", display, count)) {
					return errGrepPageFull
				}
				if len(page.entries) > before {
					totalOccurrences += count
				}
			}
		default:
			if err := searchFileWithContext(ctx, fsys, path, display, cfg, page.add); err != nil {
				return fmt.Errorf("search %s: %w", display, err)
			}
		}
		return nil
	}
	if info.IsDir() {
		err = walkGrepFiles(ctx, fsys, target.SearchDirFS, target.hiddenCredentials("."), func(path, relative string, d fs.DirEntry) error {
			err := visit(path, relative, d)
			if errors.Is(err, fs.ErrNotExist) {
				return nil
			}
			return err
		})
	} else {
		err = visit(target.SearchDirFS, pathpkg.Base(target.SearchDirFS), fs.FileInfoToDirEntry(info))
	}
	if err != nil && !errors.Is(err, errGrepPageFull) {
		return tool.Result{}, err
	}
	if err := ctx.Err(); err != nil {
		return tool.Result{}, err
	}
	if cfg.outputMode == "files_with_matches" {
		page.addFiles(files)
	}
	if page.err != nil {
		return tool.Result{}, page.err
	}
	if len(page.entries) == 0 {
		if cfg.outputMode == "files_with_matches" {
			return tool.Text("No files found"), nil
		}
		return tool.Text("No matches found"), nil
	}
	output := strings.Join(page.entries, "\n")
	limitInfo := formatGrepLimitInfo(page.truncated, cfg.headLimit, cfg.resultOffset)
	switch cfg.outputMode {
	case "files_with_matches":
		output = fmt.Sprintf("Found %d %s%s\n%s", len(page.entries), plural(len(page.entries), "file"), limitInfo, output)
	case "count":
		output += fmt.Sprintf("\n\nFound %d total %s across %d %s.", totalOccurrences, plural(totalOccurrences, "occurrence"), len(page.entries), plural(len(page.entries), "file"))
	}
	if page.truncated || cfg.resultOffset > 0 {
		notice := formatGrepPaginationNotice(page.truncated, cfg.headLimit, cfg.resultOffset)
		if page.byteLimit {
			notice += "; output byte limit reached"
		}
		if page.truncated {
			notice += fmt.Sprintf("; continue with skip: %d", searchSaturatingAdd(cfg.resultOffset, len(page.entries)))
		}
		output += "\n\n[" + notice + "]"
	}
	return tool.Text(output), nil
}
