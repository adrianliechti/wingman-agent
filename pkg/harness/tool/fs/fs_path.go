package fs

import (
	"errors"
	"fmt"
	"os"
	pathpkg "path"
	"path/filepath"
	"runtime"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/adrianliechti/wingman-agent/internal/sandboxpolicy"
	"github.com/adrianliechti/wingman-agent/pkg/vfs"
)

func expandHome(path string) string {
	if path == "~" {
		if home, err := os.UserHomeDir(); err == nil {
			return home
		}
		return path
	}
	if strings.HasPrefix(path, "~/") || strings.HasPrefix(path, `~\`) {
		if home, err := os.UserHomeDir(); err == nil {
			return filepath.Join(home, path[2:])
		}
	}
	return path
}

// A URI-style drive path may retain its leading slash after being copied into
// a tool argument. Strip it only from absolute drive paths, before containment
// checks. VolumeName is empty on Unix; on Windows the length check excludes
// UNC and device paths, while IsAbs excludes drive-relative paths.
func normalizePathArg(path string) string {
	if native, ok := strings.CutPrefix(path, "/"); ok && len(filepath.VolumeName(native)) == 2 && filepath.IsAbs(native) {
		return native
	}
	return path
}

// A Windows path such as \etc\passwd is rooted on the current drive without
// being absolute, so it must not be joined onto the workspace. Anchor it on
// the workspace volume, where a shell started in the workspace resolves it.
func anchorRootedPath(path, workingDir string) string {
	if runtime.GOOS == "windows" && path != "" && os.IsPathSeparator(path[0]) && filepath.VolumeName(path) == "" {
		return filepath.VolumeName(workingDir) + path
	}
	return path
}

func matchAllowedRoot(fsys vfs.FS, absPath string, allowedRoots []string) (rootClean, sub string, ok bool) {
	absPath = filepath.Clean(absPath)
	if rootClean, sub, ok = matchAllowedRootLiteral(absPath, allowedRoots); ok {
		return rootClean, sub, true
	}

	resolved := resolveForCompare(fsys, absPath)
	resolvedRoots := make([]string, len(allowedRoots))
	changed := resolved != absPath
	for i, allowed := range allowedRoots {
		if allowed == "" {
			continue
		}
		allowed = filepath.Clean(allowed)
		resolvedRoots[i] = resolveForCompare(fsys, allowed)
		if resolvedRoots[i] != allowed {
			changed = true
		}
	}
	if !changed {
		return "", "", false
	}

	return matchAllowedRootLiteral(resolved, resolvedRoots)
}

func matchAllowedRootLiteral(cleaned string, allowedRoots []string) (rootClean, sub string, ok bool) {
	for _, allowed := range allowedRoots {
		if allowed == "" {
			continue
		}
		allowed = filepath.Clean(allowed)
		rel, matched := relPathLiteral(cleaned, allowed)
		if !matched {
			continue
		}
		if rel == "." {
			rel = ""
		}
		// A skill directory may itself be linked outside the broader skills
		// root. Prefer its explicit grant so os.Root opens at that boundary.
		if !ok || len(rel) < len(sub) {
			rootClean, sub, ok = allowed, rel, true
		}
	}
	return rootClean, sub, ok
}

// Explicit roots take precedence over the workspace: an approved root can be
// a link located inside the workspace whose target is outside it.
func matchExplicitRoot(fsys vfs.FS, pathArg, workingDir string, allowedRoots []string) (string, string, bool) {
	if len(allowedRoots) == 0 {
		return "", "", false
	}
	if !filepath.IsAbs(pathArg) {
		pathArg = filepath.Join(workingDir, pathArg)
	}
	// Keep ordinary workspace files on the workspace handle, including their
	// original spelling in freshness notifications. Only an external target
	// needs to be opened through a separate access grant.
	if _, inside := relPathWithinWorkspace(fsys, pathArg, workingDir); inside {
		if _, inside := relPathLiteral(resolveForCompare(fsys, pathArg), resolveForCompare(fsys, workingDir)); inside {
			return "", "", false
		}
	}
	return matchAllowedRoot(fsys, pathArg, allowedRoots)
}

// pathPrefixLen reports how many bytes of path are consumed by prefix when
// compared with the platform's path case sensitivity. Byte lengths cannot be
// compared across normalized forms: lowercasing changes the encoded length of
// some runes, so the offset must come from the string being sliced.
func pathPrefixLen(path, prefix string) (int, bool) {
	i, j := 0, 0
	for j < len(prefix) {
		if i >= len(path) {
			return 0, false
		}
		pathRune, pathSize := utf8.DecodeRuneInString(path[i:])
		prefixRune, prefixSize := utf8.DecodeRuneInString(prefix[j:])
		if !equalPathRune(pathRune, prefixRune) {
			return 0, false
		}
		i += pathSize
		j += prefixSize
	}
	return i, true
}

func equalPathRune(a, b rune) bool {
	if a == b {
		return true
	}
	if runtime.GOOS == "windows" || runtime.GOOS == "darwin" {
		return unicode.ToLower(a) == unicode.ToLower(b)
	}
	return false
}

// resolveForCompare also handles paths whose parent directories do not exist
// yet. Resolution errors leave matching to the original path spelling; actual
// access still goes through os.Root.
func resolveForCompare(fsys vfs.FS, path string) string {
	if resolved, err := vfs.ResolveExistingPrefix(fsys, path); err == nil {
		return resolved
	}
	return path
}

// resolveRootPath converts absolute in-root links and Windows junctions into a
// relative path that can be retried through the existing root handle. The
// root's name must still refer to that handle's directory; retargeting a
// workspace link must not switch an already opened workspace to another tree.
func resolveRootPath(root vfs.Root, rel string) (string, bool) {
	workingDir := root.Name()
	abs := filepath.Join(workingDir, rel)
	resolved, err := vfs.ResolveExistingPrefix(root.System(), abs)
	if err != nil {
		return "", false
	}
	resolvedRoot, err := vfs.EvalSymlinks(root.System(), workingDir)
	if err != nil {
		return "", false
	}

	// No alias involved — the original failure was not link-related and a
	// retry through the same bytes would just repeat it.
	if resolved == filepath.Clean(abs) && resolvedRoot == filepath.Clean(workingDir) {
		return "", false
	}

	sub, ok := relPathLiteral(resolved, resolvedRoot)
	if !ok || sub == "" {
		return "", false
	}
	openedInfo, err := root.Stat(".")
	if err != nil {
		return "", false
	}
	namedInfo, err := root.System().Stat(resolvedRoot)
	if err != nil || !vfs.SameFile(openedInfo, namedInfo) {
		return "", false
	}

	return sub, true
}

type fileTarget struct {
	InWorkspace bool
	RootPath    string // An explicit root. Empty for the workspace and for an unconfined read.
	RelPath     string
	AbsPath     string // Always populated, including workspace targets.

	// Bind an external target to the directory validated for this request.
	rootInfo os.FileInfo
}

func (target fileTarget) displayPath() string {
	if target.InWorkspace {
		return filepath.ToSlash(filepath.Clean(target.RelPath))
	}
	return target.AbsPath
}

func fileTargetRoot(workspaceRoot vfs.Root, target fileTarget) (vfs.Root, string, func(), error) {
	if target.InWorkspace {
		return workspaceRoot, target.RelPath, nil, nil
	}
	if target.RootPath == "" {
		return nil, target.AbsPath, nil, nil
	}
	r, err := vfs.OpenRoot(workspaceRoot.System(), target.RootPath)
	if err != nil {
		return nil, "", nil, err
	}
	info, err := r.Stat(".")
	if err == nil && !vfs.SameFile(target.rootInfo, info) {
		err = fmt.Errorf("allowed root %q changed after path validation", target.RootPath)
	}
	if err != nil {
		_ = r.Close()
		return nil, "", nil, err
	}
	return r, target.RelPath, func() { _ = r.Close() }, nil
}

// accessFileTarget shares root ownership and link retries across file operations.
// An unrestricted operation is selected only for an unconfined read;
// a failed rooted operation must never fall back to unrestricted filesystem I/O.
func accessFileTarget[T any](root vfs.Root, target fileTarget, within func(vfs.Root, string) (T, error), unrestricted func(string) (T, error)) (T, error) {
	targetRoot, path, closeRoot, err := fileTargetRoot(root, target)
	if err != nil {
		var zero T
		return zero, err
	}
	if closeRoot != nil {
		defer closeRoot()
	}
	if targetRoot == nil {
		return unrestricted(path)
	}
	value, err := within(targetRoot, path)
	if err != nil {
		if sub, ok := resolveRootPath(targetRoot, path); ok {
			return within(targetRoot, sub)
		}
	}
	return value, err
}

func statFileTarget(root vfs.Root, target fileTarget) (os.FileInfo, error) {
	return accessFileTarget(root, target, vfs.Root.Stat, root.System().Stat)
}

func readFileTarget(root vfs.Root, target fileTarget) ([]byte, error) {
	return accessFileTarget(root, target, vfs.Root.ReadFile, func(name string) ([]byte, error) {
		return vfs.ReadFile(root.System(), name)
	})
}

func openFileTarget(root vfs.Root, target fileTarget) (vfs.File, error) {
	return accessFileTarget(root, target, func(r vfs.Root, name string) (vfs.File, error) {
		return r.OpenFile(name, vfs.ReadFlags, 0)
	}, func(name string) (vfs.File, error) { return root.System().OpenFile(name, vfs.ReadFlags, 0) })
}

func cleanPathArg(pathArg, workingDir string) string {
	pathArg = anchorRootedPath(expandHome(normalizePathArg(pathArg)), workingDir)
	// Judge a relative path that climbs out of the workspace like its absolute form.
	if clean := filepath.Clean(pathArg); clean == ".." || strings.HasPrefix(clean, ".."+string(filepath.Separator)) {
		pathArg = filepath.Join(workingDir, clean)
	}
	return pathArg
}

// matchFileTarget selects the access grant that admits a path: an explicit root or the workspace.
func matchFileTarget(fsys vfs.FS, pathArg, workingDir string, allowedRoots []string, action string) (fileTarget, error) {
	pathArg = cleanPathArg(pathArg, workingDir)

	rootClean, sub, allowed := matchExplicitRoot(fsys, pathArg, workingDir, allowedRoots)
	if !allowed {
		if rel, ok := relPathWithinWorkspace(fsys, pathArg, workingDir); ok {
			return fileTarget{InWorkspace: true, RelPath: rel, AbsPath: filepath.Join(workingDir, rel)}, nil
		}
		return fileTarget{}, fmt.Errorf("cannot %s: outside workspace and allowed roots: path %q (workspace %q)", action, pathArg, workingDir)
	}

	if sub == "" {
		sub = "."
	}
	return fileTarget{RootPath: rootClean, RelPath: sub, AbsPath: filepath.Join(rootClean, sub)}, nil
}

// matchReadTarget admits any path unless readRoots confine it, as the shell sandbox does; a workspace link that leaves the workspace then reads as the outside path it names.
func matchReadTarget(fsys vfs.FS, pathArg, workingDir string, readRoots []string, action string) (fileTarget, error) {
	cleaned := cleanPathArg(pathArg, workingDir)
	absPath := cleaned
	if !filepath.IsAbs(absPath) {
		absPath = filepath.Join(workingDir, absPath)
	}
	if len(readRoots) > 0 || !onLocalVolume(absPath) {
		return matchFileTarget(fsys, pathArg, workingDir, readRoots, action)
	}
	resolved := resolveForCompare(fsys, absPath)
	if !onLocalVolume(resolved) {
		return matchFileTarget(fsys, pathArg, workingDir, readRoots, action)
	}
	if rel, ok := relPathWithinWorkspace(fsys, cleaned, workingDir); ok {
		if _, ok := relPathLiteral(resolved, resolveForCompare(fsys, workingDir)); ok {
			return fileTarget{InWorkspace: true, RelPath: rel, AbsPath: filepath.Join(workingDir, rel)}, nil
		}
	}
	return fileTarget{AbsPath: filepath.Clean(absPath)}, nil
}

// onLocalVolume keeps unconfined reads off Windows UNC and device paths: opening one contacts the host or device it names.
func onLocalVolume(path string) bool {
	return runtime.GOOS != "windows" || len(filepath.VolumeName(path)) == 2
}

// checkCredentialTarget refuses a target that resolves into a credential store,
// whichever root admitted it. The check runs per call: a link can be created or
// retargeted long after the roots were granted.
func checkCredentialTarget(guard sandboxpolicy.CredentialGuard, target fileTarget, pathArg, action string) error {
	err := guard.Check(target.AbsPath)
	if denied, ok := errors.AsType[*sandboxpolicy.CredentialError](err); ok {
		denied.Path = pathArg
	}
	if err != nil {
		return fmt.Errorf("cannot %s: %w; file tools do not access credential stores", action, err)
	}
	return nil
}

// resolveReadTarget gives an unconfined read inside a write root the target an edit gets, so both track one file.
func resolveReadTarget(fsys vfs.FS, pathArg, workingDir string, readRoots, writeRoots []string, action string, guard sandboxpolicy.CredentialGuard) (fileTarget, error) {
	target, err := matchReadTarget(fsys, pathArg, workingDir, readRoots, action)
	if err != nil {
		return fileTarget{}, err
	}
	// Record an unconfined read of a writable file under the same root as an
	// edit, so freshness can distinguish an external change from our own edit.
	if len(readRoots) == 0 && !target.InWorkspace && len(writeRoots) > 0 {
		if grant, sub, ok := matchAllowedRoot(fsys, target.AbsPath, writeRoots); ok {
			if _, inside := relPathLiteral(resolveForCompare(fsys, target.AbsPath), resolveForCompare(fsys, grant)); inside {
				target.RootPath, target.RelPath = grant, filepath.Clean(sub)
			}
		}
	}
	return bindFileTarget(fsys, target, pathArg, action, guard)
}

func resolveFileTarget(fsys vfs.FS, pathArg, workingDir string, allowedRoots []string, action string) (fileTarget, error) {
	return resolveGuardedTarget(fsys, pathArg, workingDir, allowedRoots, action, sandboxpolicy.NewCredentialGuardIn(fsys, workingDir))
}

func resolveGuardedTarget(fsys vfs.FS, pathArg, workingDir string, allowedRoots []string, action string, guard sandboxpolicy.CredentialGuard) (fileTarget, error) {
	target, err := matchFileTarget(fsys, pathArg, workingDir, allowedRoots, action)
	if err != nil {
		return target, err
	}
	return bindFileTarget(fsys, target, pathArg, action, guard)
}

func bindFileTarget(fsys vfs.FS, target fileTarget, pathArg, action string, guard sandboxpolicy.CredentialGuard) (fileTarget, error) {
	if target.RootPath != "" {
		target.RootPath = resolveForCompare(fsys, target.RootPath)
		target.AbsPath = filepath.Join(target.RootPath, target.RelPath)
		r, err := vfs.OpenRoot(fsys, target.RootPath)
		if err != nil {
			return fileTarget{}, fmt.Errorf("cannot %s: open allowed root %q: %w", action, target.RootPath, err)
		}
		defer r.Close()
		// Capture identity through the handle: Windows may defer loading a file
		// ID for pathname-based Stat until SameFile, after the path has changed.
		target.rootInfo, err = r.Stat(".")
		if err != nil {
			return fileTarget{}, fmt.Errorf("cannot %s: stat allowed root %q: %w", action, target.RootPath, err)
		}
	}
	// Checked after binding, so the vetted directory is the one later opened.
	if err := checkCredentialTarget(guard, target, pathArg, action); err != nil {
		return fileTarget{}, err
	}
	return target, nil
}

type searchTarget struct {
	Root        vfs.Root
	SearchDirFS string
	close       func()

	reportPrefix string
	reportFile   string // Explicit file named through an external alias.

	// credentials prunes stores that lie inside the searched directory.
	credentials sandboxpolicy.CredentialGuard
}

// credentialFilter is the per-entry test for a walk beneath base, a
// slash-separated directory relative to Root. It reports whether the entry
// name in the directory dir (relative to base) is a credential store.
type credentialFilter func(dir, name string, info func() (os.FileInfo, error)) bool

func (st *searchTarget) hiddenCredentials(base string) credentialFilter {
	resolved := sandboxpolicy.CanonicalIn(st.Root.System(), filepath.Join(st.Root.Name(), filepath.FromSlash(base)))
	return func(dir, name string, info func() (os.FileInfo, error)) bool {
		return st.credentials.Named(name) && st.credentials.Hides(filepath.Join(resolved, filepath.FromSlash(dir), name), info)
	}
}

func (st *searchTarget) Close() {
	if st.close != nil {
		st.close()
	}
}

func (st *searchTarget) ReportPath(fsPath string) string {
	if st.reportFile != "" {
		return st.reportFile
	}
	if st.reportPrefix == "" {
		return filepath.FromSlash(fsPath)
	}
	return filepath.Join(st.reportPrefix, filepath.FromSlash(fsPath))
}

func resolveSearchTarget(pathArg, workingDir string, workspaceRoot vfs.Root, readRoots []string, action string) (*searchTarget, error) {
	fsys := workspaceRoot.System()
	target, err := matchReadTarget(fsys, pathArg, workingDir, readRoots, action)
	if err != nil {
		return nil, err
	}
	credentials := sandboxpolicy.NewCredentialGuardIn(fsys, workingDir)
	if err := checkCredentialTarget(credentials, target, pathArg, action); err != nil {
		return nil, err
	}
	if target.InWorkspace {
		searchDirFS := pathpkg.Clean(filepath.ToSlash(target.RelPath))
		return (&searchTarget{Root: workspaceRoot, SearchDirFS: searchDirFS, credentials: credentials}).resolveLinks(), nil
	}

	rootClean, sub := target.RootPath, target.RelPath
	reportPrefix := rootClean
	var reportFile string
	if rootClean == "" {
		// An unconfined search still needs a directory handle to walk. For a
		// single file, anchor at its parent and search just that filename.
		rootClean, sub = resolveForCompare(fsys, target.AbsPath), "."
		reportPrefix = target.AbsPath
		info, err := fsys.Stat(rootClean)
		if err != nil {
			return nil, fmt.Errorf("cannot %s: stat path %q: %w", action, rootClean, err)
		}
		if !info.IsDir() {
			rootClean, sub = filepath.Dir(rootClean), filepath.Base(rootClean)
			reportPrefix = filepath.Dir(target.AbsPath)
			reportFile = filepath.Base(target.AbsPath)
		}
	}

	r, err := vfs.OpenRoot(fsys, rootClean)
	if err != nil {
		return nil, fmt.Errorf("cannot %s: open search root %q: %w", action, rootClean, err)
	}

	if rel, ok := relPathLiteral(reportPrefix, workingDir); ok {
		reportPrefix = rel
		if rel == "." {
			reportPrefix = ""
		}
	}
	if reportFile != "" {
		reportFile = filepath.Join(reportPrefix, reportFile)
	}
	return (&searchTarget{
		reportFile:   reportFile,
		Root:         r,
		SearchDirFS:  filepath.ToSlash(sub),
		reportPrefix: reportPrefix,
		close:        func() { r.Close() },
		credentials:  credentials,
	}).resolveLinks(), nil
}

// resolveLinks handles explicitly requested paths through in-root links for
// both workspace and allowed-root searches. OpenRoot on the existing handle
// keeps directory replacement from redirecting the search outside its boundary.
func (st *searchTarget) resolveLinks() *searchTarget {
	if st.SearchDirFS == "." {
		return st
	}
	if _, err := st.Root.Stat(st.SearchDirFS); err == nil {
		return st
	}
	resolved, ok := resolveRootPath(st.Root, filepath.FromSlash(st.SearchDirFS))
	if !ok {
		return st
	}

	info, err := st.Root.Stat(resolved)
	if err != nil {
		return st
	}

	prefix := st.ReportPath(st.SearchDirFS)
	dir, sub := resolved, "."
	if !info.IsDir() {
		dir, sub = filepath.Dir(resolved), filepath.Base(resolved)
		prefix = filepath.Dir(prefix)
	}

	r, err := st.Root.OpenRoot(dir)
	if err != nil {
		return st
	}

	st.Close()
	return &searchTarget{
		Root:         r,
		SearchDirFS:  filepath.ToSlash(sub),
		reportPrefix: prefix,
		close:        func() { r.Close() },
		credentials:  st.credentials,
	}
}

func relPathWithinWorkspace(fsys vfs.FS, absPath, workingDir string) (string, bool) {
	if rel, ok := relPathLiteral(absPath, workingDir); ok {
		return rel, true
	}

	// The path or the workspace may be spelled through an alias (symlink,
	// macOS /tmp, a Windows junction like C:\dev); retry on resolved paths.
	absPath = filepath.Clean(absPath)
	workingDir = filepath.Clean(workingDir)
	resolvedPath := resolveForCompare(fsys, absPath)
	resolvedDir := resolveForCompare(fsys, workingDir)
	if resolvedPath == absPath && resolvedDir == workingDir {
		return "", false
	}

	return relPathLiteral(resolvedPath, resolvedDir)
}

func relPathLiteral(absPath, workingDir string) (string, bool) {
	if !filepath.IsAbs(absPath) {
		return filepath.FromSlash(absPath), true
	}

	absPath = filepath.Clean(absPath)
	workingDir = filepath.Clean(workingDir)
	if rel, err := filepath.Rel(workingDir, absPath); err == nil && filepath.IsLocal(rel) {
		return rel, true
	}

	// filepath.Rel is case-sensitive on macOS. Preserve the existing
	// platform case-folding policy without losing the target's original bytes.
	if consumed, matched := pathPrefixLen(absPath, workingDir); matched {
		if consumed == len(absPath) {
			return ".", true
		}
		if strings.HasSuffix(workingDir, string(filepath.Separator)) {
			return absPath[consumed:], true
		}
		if absPath[consumed] == filepath.Separator {
			return absPath[consumed+1:], true
		}
	}
	return "", false
}

func normalizePathForComparison(path string) string {
	if runtime.GOOS == "windows" || runtime.GOOS == "darwin" {
		return strings.ToLower(path)
	}
	return path
}
