package agent

import (
	"errors"
	"fmt"
	"io/fs"
	"path/filepath"
	"slices"
	"strings"

	"github.com/adrianliechti/wingman-agent/internal/hostenv"
	"github.com/adrianliechti/wingman-agent/internal/sandboxpolicy"
	"github.com/adrianliechti/wingman-agent/pkg/layout"
	"github.com/adrianliechti/wingman-agent/pkg/vfs"
)

var instructionFileNames = []string{"AGENTS.md", "CLAUDE.md"}

type instructionEntry struct {
	path, rel   string
	credentials sandboxpolicy.CredentialGuard
	info        fs.FileInfo
	err         error
}

type instructionFile struct {
	info    fs.FileInfo // Last successful read; nil if the source has never loaded.
	content string
	warning string
}

// Cache each source independently: one unreadable file must not erase its
// guidance or prevent confirmed edits and deletions in other sources.
type instructionCache struct {
	files map[string]instructionFile
}

// load returns the instructions and the warnings that are new since the last
// load. A warning repeats only once its text changes or its cause has cleared.
func (c *instructionCache) load(fsys vfs.System, wd string) (string, []string) {
	result, files, warnings := renderInstructions(findInstructions(fsys, wd), c.files)
	c.files = files
	return result, warnings
}

func findInstructions(fsys vfs.System, wd string) []instructionEntry {
	wd = filepath.Clean(wd)
	credentials := sandboxpolicy.NewCredentialGuardIn(fsys, wd)
	var found []instructionEntry
	// Broader guidance first, most-specific last.
	for _, dir := range slices.Backward(layout.RepositoryDirsIn(fsys, wd)) {
		for _, name := range instructionFileNames {
			p := filepath.Join(dir, name)
			info, err := fsys.Stat(p)
			if errors.Is(err, fs.ErrNotExist) {
				continue
			}
			// The repository controls these files and their content reaches the
			// prompt, so a link into a credential store is not followed.
			if err == nil {
				err = credentials.Check(p)
			}
			rel, _ := filepath.Rel(wd, p)
			found = append(found, instructionEntry{credentials: credentials, path: p, rel: rel, info: info, err: err})
		}
	}
	return found
}

func renderInstructions(entries []instructionEntry, previous map[string]instructionFile) (string, map[string]instructionFile, []string) {
	var result strings.Builder
	files := make(map[string]instructionFile, len(entries))
	seen := make(map[string]bool, len(entries))
	var warnings []string
	for _, e := range entries {
		cached := previous[e.path]
		err := e.err
		if err == nil && (cached.info == nil || cached.warning != "" || !cached.info.ModTime().Equal(e.info.ModTime()) || cached.info.Size() != e.info.Size()) {
			var data []byte
			data, err = e.credentials.ReadFile(e.path)
			if err == nil {
				cached = instructionFile{info: e.info, content: strings.TrimSpace(string(data))}
			}
		}
		if denied, ok := errors.AsType[*sandboxpolicy.CredentialError](err); ok {
			warning := fmt.Sprintf("skipped instructions from %s: it resolves into protected credential location %s", e.path, denied.Store)
			if warning != cached.warning {
				warnings = append(warnings, warning)
			}
			// Nothing read through the link is kept, not even earlier content.
			files[e.path] = instructionFile{warning: warning}
			continue
		}
		if errors.Is(err, fs.ErrNotExist) {
			// The source disappeared between discovery and reading.
			continue
		}
		if err != nil {
			warning := fmt.Sprintf("could not refresh instructions from %s: %v", e.path, err)
			if cached.info != nil {
				warning += "; keeping the last successfully loaded content"
			}
			if warning != cached.warning {
				warnings = append(warnings, warning)
			}
			cached.warning = warning
		}
		files[e.path] = cached
		if cached.content == "" || seen[cached.content] {
			continue
		}
		seen[cached.content] = true
		if result.Len() > 0 {
			result.WriteString("\n\n---\n\n")
		}
		fmt.Fprintf(&result, "From %s:\n\n%s", e.rel, cached.content)
	}
	return result.String(), files, warnings
}

func (s *sessionState) instructions() string {
	s.instructionsMu.Lock()
	ws := s.parent.workspace
	result, warnings := s.instructionCache.load(ws.System(), ws.RootPath)
	s.instructionsMu.Unlock()
	for _, warning := range warnings {
		s.parent.warn(s.id, warning)
	}
	return result
}

// warningUI is implemented by front ends that can show a non-fatal warning in
// a session's transcript.
type warningUI interface {
	Warn(sessionID, message string)
}

// warn reports a problem the user should know about without failing the turn.
// Without a front end that can show it, the warning goes to stderr.
func (a *Agent) warn(sessionID, message string) {
	if ui, ok := a.currentUI().(warningUI); ok {
		ui.Warn(sessionID, message)
		return
	}
	fmt.Fprintln(hostenv.Diagnostics(a.workspace.System()), "warning: "+message)
}
