package fs

import (
	"cmp"
	"container/heap"
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"strings"
	"time"

	"github.com/bmatcuk/doublestar/v4"

	"github.com/adrianliechti/wingman-agent/pkg/harness/tool"
)

// GlobTool searches any path. Read roots confine it to the workspace and those roots.
func GlobTool(root *os.Root, allowedReadRoots ...string) tool.Tool {
	return tool.Tool{
		Name:   "glob",
		Effect: tool.StaticEffect(tool.EffectReadOnly),

		Description: "Find files newest first, including dotfiles and ignored files. Skip VCS directories and symlinks during traversal. Basenames like *.go recurse. Patterns with / are relative to path. Absolute patterns override path and preserve depth.",

		Parameters: map[string]any{
			"type": "object",
			"properties": map[string]any{
				"skip":    map[string]any{"type": "integer", "minimum": 0, "description": "Use returned skip for the next page."},
				"pattern": map[string]any{"type": "string", "description": "Glob such as src/**/*.ts."},
				"path":    map[string]any{"type": "string", "description": "Search directory (default workspace). " + readPathScope(allowedReadRoots)},
			},
			"required":             []string{"pattern"},
			"additionalProperties": false,
		},

		Execute: func(ctx context.Context, args map[string]any) (tool.Result, error) {
			if err := ctx.Err(); err != nil {
				return tool.Result{}, err
			}
			pattern, ok := args["pattern"].(string)

			if !ok || strings.TrimSpace(pattern) == "" {
				return tool.Result{}, fmt.Errorf("pattern is required")
			}
			skip, _, err := tool.NonNegIntArg(args, "skip")
			if err != nil {
				return tool.Result{}, err
			}
			searchDir := "."

			if value, exists := args["path"]; exists && value != nil {
				p, ok := value.(string)
				if !ok {
					return tool.Result{}, fmt.Errorf("path must be a string")
				}
				if p != "" {
					searchDir = p
				}
			}

			workingDir := root.Name()

			target, pattern, absolutePattern, err := resolveGlobSearch(searchDir, pattern, workingDir, root, allowedReadRoots)
			if err != nil {
				if absolutePattern && errors.Is(err, fs.ErrNotExist) {
					return tool.Text("No files found"), nil
				}
				return tool.Result{}, err
			}
			defer target.Close()

			if _, err := doublestar.Match(pattern, ""); err != nil {
				return tool.Result{}, fmt.Errorf("invalid glob pattern: %w", err)
			}

			for component := range strings.SplitSeq(target.SearchDirFS, "/") {
				if vcsDirs[component] {
					return tool.Text("No files found"), nil
				}
			}

			info, err := target.Root.Stat(target.SearchDirFS)

			if err != nil {
				if absolutePattern && errors.Is(err, fs.ErrNotExist) {
					return tool.Text("No files found"), nil
				}
				return tool.Result{}, fmt.Errorf("stat path %q: %w", searchDir, err)
			}

			if !info.IsDir() {
				if absolutePattern {
					return tool.Text("No files found"), nil
				}
				return tool.Result{}, fmt.Errorf("path is not a directory: %s", searchDir)
			}
			// Open the literal search directory separately so brackets, braces,
			// and other glob metacharacters in its name are never interpreted.
			searchRoot, err := target.Root.OpenRoot(target.SearchDirFS)
			if err != nil {
				return tool.Result{}, fmt.Errorf("open search directory: %w", err)
			}
			defer searchRoot.Close()
			fsys := globSearchFS{guardedSearchFS: guardedSearchFS{searchRoot, target.credentials}, ctx: ctx, hidden: target.hiddenCredentials(target.SearchDirFS)}
			// A literal glob may use only Stat. Check the opened search directory
			// here as well as every directory opened while walking below it.
			dir, err := fsys.guardedSearchFS.Open(".")
			if err != nil {
				return tool.Result{}, err
			}
			dir.Close()
			var results globResults
			page := searchPage{skip: skip, limit: searchResultBudget}
			retain := page.retainFiles()

			err = fsys.walk(pattern, func(p string, d fs.DirEntry) error {
				if err := ctx.Err(); err != nil {
					return err
				}
				info, err := d.Info()
				if errors.Is(err, fs.ErrNotExist) {
					return nil // A file removed while walking is no longer a match.
				}
				if err != nil {
					return err
				}
				if !info.Mode().IsRegular() {
					return nil
				}
				results.keep(globFile{path: target.ReportPath(path.Join(target.SearchDirFS, p)), modTime: info.ModTime()}, retain)
				return nil
			})

			if err != nil {
				return tool.Result{}, fmt.Errorf("failed to search directory: %w", err)
			}
			if err := ctx.Err(); err != nil {
				return tool.Result{}, err
			}

			page.addFiles(results)
			if page.err != nil {
				return tool.Result{}, page.err
			}
			if len(page.entries) == 0 {
				return tool.Text("No files found"), nil
			}
			output := strings.Join(page.entries, "\n")
			if page.truncated {
				output += fmt.Sprintf("\n[Results truncated; continue with skip: %d]", skip+len(page.entries))
			}
			return tool.Text(output), nil
		},
	}
}

func resolveGlobSearch(searchDir, pattern, workingDir string, workspaceRoot *os.Root, allowedReadRoots []string) (*searchTarget, string, bool, error) {
	rawPattern := anchorRootedPath(expandHome(normalizePathArg(pattern)), workingDir)
	pattern = filepath.ToSlash(rawPattern)

	if filepath.IsAbs(rawPattern) {
		dir, rest := splitAbsoluteGlobPattern(rawPattern, pattern, workingDir, allowedReadRoots)
		target, err := resolveSearchTarget(dir, workingDir, workspaceRoot, allowedReadRoots, "search")
		if err != nil {
			return nil, "", true, err
		}
		return target, rest, true, nil
	}

	target, err := resolveSearchTarget(searchDir, workingDir, workspaceRoot, allowedReadRoots, "search")
	if err != nil {
		return nil, "", false, err
	}
	return target, normalizeGlobPattern(pattern), false, nil
}

func splitAbsoluteGlobPattern(rawPattern, slashPattern, workingDir string, allowedReadRoots []string) (string, string) {
	if rel, ok := relPathWithinWorkspace(rawPattern, workingDir); ok && rel != "." {
		subDir, rest := doublestar.SplitPattern(filepath.ToSlash(rel))
		return filepath.Join(workingDir, filepath.FromSlash(subDir)), rest
	}
	if rootClean, sub, ok := matchExplicitRoot(rawPattern, workingDir, allowedReadRoots); ok && sub != "" {
		subDir, rest := doublestar.SplitPattern(filepath.ToSlash(sub))
		return filepath.Join(rootClean, filepath.FromSlash(subDir)), rest
	}
	dir, rest := doublestar.SplitPattern(slashPattern)
	return filepath.FromSlash(dir), rest
}

type globFile struct {
	path    string
	modTime time.Time
}

func compareGlobFiles(a, b globFile) int {
	return cmp.Or(b.modTime.Compare(a.modTime), cmp.Compare(a.path, b.path))
}

// The oldest retained match is at the root.
type globResults []globFile

func (r *globResults) keep(item globFile, retain int) {
	if len(*r) < retain {
		heap.Push(r, item)
	} else if compareGlobFiles(item, (*r)[0]) < 0 {
		(*r)[0] = item
		heap.Fix(r, 0)
	}
}

func (r globResults) Len() int           { return len(r) }
func (r globResults) Less(i, j int) bool { return compareGlobFiles(r[i], r[j]) > 0 }
func (r globResults) Swap(i, j int)      { r[i], r[j] = r[j], r[i] }
func (r *globResults) Push(value any)    { *r = append(*r, value.(globFile)) }
func (r *globResults) Pop() any {
	last := (*r)[len(*r)-1]
	*r = (*r)[:len(*r)-1]
	return last
}

// Check every filesystem access, including literal pattern prefixes that
// doublestar can otherwise follow without visiting their directory entries.
type globSearchFS struct {
	guardedSearchFS
	ctx context.Context
	// hidden reports credential stores inside the searched directory.
	hidden credentialFilter
}

// errCredentialStore answers a pattern that names a credential store. A
// recursive walk never reaches it: ReadDir omits such entries.
var errCredentialStore = errors.New("protected credential location; file tools do not access credential stores")

func (f globSearchFS) Stat(name string) (fs.FileInfo, error) {
	if !fs.ValidPath(name) {
		return nil, &fs.PathError{Op: "stat", Path: name, Err: fs.ErrInvalid}
	}
	var info fs.FileInfo
	prefix := ""
	for component := range strings.SplitSeq(name, "/") {
		if err := f.ctx.Err(); err != nil {
			return nil, err
		}
		parent := prefix
		prefix = path.Join(prefix, component)
		var err error
		info, err = f.root.Lstat(prefix)
		if err != nil {
			return nil, err
		}
		if info.Mode()&fs.ModeSymlink != 0 || (info.IsDir() && vcsDirs[component]) {
			return nil, &fs.PathError{Op: "stat", Path: name, Err: fs.ErrNotExist}
		}
		if f.hidden != nil && f.hidden(parent, component, func() (os.FileInfo, error) { return info, nil }) {
			return nil, &fs.PathError{Op: "stat", Path: prefix, Err: errCredentialStore}
		}
	}
	return info, nil
}

func (f globSearchFS) Open(name string) (fs.File, error) {
	if _, err := f.Stat(name); err != nil {
		return nil, err
	}
	return f.guardedSearchFS.Open(name)
}

func (f globSearchFS) ReadDir(name string) ([]fs.DirEntry, error) {
	if _, err := f.Stat(name); err != nil {
		return nil, err
	}
	return f.readDir(name, name)
}

func (f globSearchFS) readDir(name, relative string) ([]fs.DirEntry, error) {
	entries, err := fs.ReadDir(f.guardedSearchFS, name)
	if err != nil {
		return nil, err
	}
	filtered := entries[:0]
	for _, e := range entries {
		if err := f.ctx.Err(); err != nil {
			return nil, err
		}
		if e.Type()&fs.ModeSymlink != 0 || (e.IsDir() && vcsDirs[e.Name()]) {
			continue
		}
		if f.hidden != nil && f.hidden(relative, e.Name(), e.Info) {
			continue
		}
		filtered = append(filtered, e)
	}
	return filtered, nil
}

func (f globSearchFS) walk(pattern string, visit doublestar.GlobWalkFunc) error {
	// For **/name, GlobWalk lists each directory once to match names and
	// again to find subdirectories. Do both in one pass. Leave path and
	// brace expansion to GlobWalk, including its literal prefix checks.
	if base, ok := strings.CutPrefix(pattern, "**/"); ok && base != "" && !strings.ContainsAny(base, "/{") {
		return f.walkBasenames(".", base, visit)
	}
	return doublestar.GlobWalk(f, pattern, visit, doublestar.WithFilesOnly(), doublestar.WithNoFollow(), doublestar.WithFailOnIOErrors())
}

func (f globSearchFS) walkBasenames(dir, pattern string, visit doublestar.GlobWalkFunc) error {
	entries, err := f.readDir(".", dir)
	if err != nil {
		return err
	}
	for _, e := range entries {
		if err := f.ctx.Err(); err != nil {
			return err
		}
		if e.IsDir() {
			if err := f.walkChild(dir, e, pattern, visit); err != nil && !errors.Is(err, fs.ErrNotExist) {
				return err
			}
		} else if doublestar.MatchUnvalidated(pattern, e.Name()) {
			if err := visit(path.Join(dir, e.Name()), e); err != nil {
				return err
			}
		}
	}
	return nil
}

// Pin each child relative to its parent so deeper searches don't reopen
// every ancestor. Skip a directory replaced between listing and opening.
func (f globSearchFS) walkChild(dir string, e fs.DirEntry, pattern string, visit doublestar.GlobWalkFunc) error {
	listed, err := e.Info()
	if err != nil {
		return err
	}
	child, err := f.root.OpenRoot(e.Name())
	if err != nil {
		return err
	}
	defer child.Close()
	opened, err := child.Stat(".")
	if err != nil {
		return err
	}
	if !os.SameFile(listed, opened) {
		return nil
	}
	f.root = child
	return f.walkBasenames(path.Join(dir, e.Name()), pattern, visit)
}

func normalizeGlobPattern(pattern string) string {
	pattern = filepath.ToSlash(pattern)
	recursive := !strings.Contains(pattern, "/")
	for strings.HasPrefix(pattern, "./") {
		pattern = strings.TrimPrefix(pattern, "./")
	}
	if pattern == "" || !recursive {
		return pattern
	}
	return "**/" + pattern
}
