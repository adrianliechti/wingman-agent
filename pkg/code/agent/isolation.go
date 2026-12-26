package agent

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/adrianliechti/wingman-agent/pkg/changes"
	"github.com/adrianliechti/wingman-agent/pkg/code/prompt"
	"github.com/adrianliechti/wingman-agent/pkg/harness/tool"
	"github.com/adrianliechti/wingman-agent/pkg/harness/tool/fs"
	"github.com/adrianliechti/wingman-agent/pkg/harness/tool/shell"
	"github.com/adrianliechti/wingman-agent/pkg/harness/tool/subagent"
	"github.com/adrianliechti/wingman-agent/pkg/worktree"
)

// maxListedChanges bounds the files a report names. Preview has the rest.
const maxListedChanges = 40

// linkedGitRoots lists what commands must be able to write so that Git works
// in a linked worktree, whose metadata lies outside it. The configuration and
// hooks all worktrees share stay read-only.
func linkedGitRoots(dir string) []string {
	state, err := changes.ReadState(dir)
	if err != nil || !state.Linked() {
		return nil
	}
	return []string{
		state.GitDir,
		filepath.Join(state.CommonDir, "objects"),
		filepath.Join(state.CommonDir, "refs"),
		filepath.Join(state.CommonDir, "logs"),
	}
}

// WorktreeDescriptions supplies titles for agents still in the session
// registry. Git's saved work remains usable without these optional labels.
func (a *Agent) WorktreeDescriptions() map[string]string {
	a.mu.Lock()
	defer a.mu.Unlock()
	names := make(map[string]string)
	for _, s := range a.sessions {
		for _, t := range s.resources.tasks.List() {
			names[worktree.AgentName(t.AgentID)] = t.Description
		}
	}
	return names
}

// isolate opens the private checkout of an agent, with tools that work there.
func (s *sessionState) isolate(ctx context.Context, agentID string) (*subagent.Checkout, error) {
	ws := s.parent.workspace
	checkout, err := worktree.Open(ctx, ws.RootPath, worktree.AgentName(agentID))
	if err != nil {
		return nil, err
	}
	resumed, err := checkout.Create(ctx)
	if err != nil {
		checkout.Close()
		return nil, err
	}
	root, err := os.OpenRoot(checkout.Dir)
	if err != nil {
		defer checkout.Close()
		_, collectErr := checkout.Collect(context.WithoutCancel(ctx))
		return nil, errors.Join(err, collectErr)
	}

	shellOpts := *s.scriptOptions.Shell
	shellOpts.ExtraWritableRoots = append(slices.Clone(shellOpts.ExtraWritableRoots), linkedGitRoots(checkout.Dir)...)
	manager := shell.NewExecManager(nil)
	own := fs.Tools(root, &fs.Options{
		AllowedReadRoots:  s.fileReadRoots,
		AllowedWriteRoots: s.fileWriteRoots,
		Freshness:         fs.NewFreshness(root),
	})
	if !s.parent.cfg.DisableShell {
		own = append(own, shell.ExecTools(manager, checkout.Dir, s.parent.prompts, &shellOpts)...)
	}
	tools := func() []tool.Tool {
		// Language servers only know the shared files.
		mcpTools, _ := ws.ManagedTools()
		shared := slices.DeleteFunc(slices.Concat(s.tools, mcpTools), func(t tool.Tool) bool {
			return slices.ContainsFunc(own, func(o tool.Tool) bool { return o.Name == t.Name })
		})
		return append(slices.Clone(own), shared...)
	}
	return &subagent.Checkout{
		Dir:     checkout.Dir,
		Resumed: resumed,
		Tools:   tools,
		Context: func(tools []tool.Tool) string {
			_, data := instructionTemplate("", s.instructionsData())
			data.ToolNames, data.EditCheck = promptToolNames(tools), editChecks(tools)
			data.WorkingDir, data.WorktreeOf = checkout.Dir, ws.RootPath
			data.FileWriteRoots = promptRoots(append([]string{checkout.Dir}, s.fileWriteRoots...))
			if len(s.fileReadRoots) > 0 {
				data.FileReadRoots = promptRoots(append([]string{checkout.Dir}, s.fileReadRoots...))
			}
			data.ShellContext = shell.ExecutionContext(checkout.Dir, &shellOpts)
			data.Git = nil // The worktree guidance covers it.
			return prompt.BuildAgentContext(data)
		},
		Close: func(ctx context.Context) (string, error) {
			defer checkout.Close()
			manager.CloseAndWait()
			_ = root.Close()
			pending, err := checkout.Collect(ctx)
			if err != nil {
				return "", err
			}
			return describePending(checkout.ID, pending), nil
		},
	}, nil
}

func describePending(id string, pending *worktree.Pending) string {
	if pending == nil {
		return "\n\nIt left no file changes in its worktree."
	}
	var b strings.Builder
	fmt.Fprintf(&b, "\n\nChanges in its worktree, not in the shared files yet (%s):\n", plural(len(pending.Changes), "file"))
	for i, change := range pending.Changes {
		if i == maxListedChanges {
			fmt.Fprintf(&b, "  and %d more\n", len(pending.Changes)-i)
			break
		}
		fmt.Fprintf(&b, "  %s %s\n", change.Status, change.Path)
	}
	if pending.Outside > 0 {
		fmt.Fprintf(&b, "%s outside this workspace changed too and cannot be applied.\n", plural(pending.Outside, "file"))
	}
	fmt.Fprintf(&b, "Review with %s using id %s and preview=true. Omit preview to apply the selected files.", subagent.ApplyToolName, id)
	return b.String()
}

// applyTool brings the changes of isolated agents into the shared files.
func (s *sessionState) applyTool() tool.Tool {
	return tool.Tool{
		Name: subagent.ApplyToolName,
		Description: strings.Join([]string{
			"Bring the changes of a finished agent that ran with isolation=worktree into the shared files. Review them first.",
			"Files that changed here meanwhile are merged. A file whose edits collide is left as it is and stays pending, and the result names it. The changes arrive uncommitted.",
			"With discard the changes are dropped for good instead.",
		}, "\n"),
		Effect: tool.StaticEffect(tool.EffectMutates),
		Parameters: map[string]any{
			"type": "object",
			"properties": map[string]any{
				"id":      map[string]any{"type": "string", "description": "Task id or full worktree id from its report or wingman worktree list."},
				"paths":   map[string]any{"type": "array", "items": map[string]any{"type": "string"}, "description": "Only these files, as the agent's report lists them. The others stay pending. Omit for all."},
				"preview": map[string]any{"type": "boolean", "description": "Show the agent's patch without applying it."},
				"discard": map[string]any{"type": "boolean", "description": "Drop all pending changes of the agent."},
			},
			"required":             []string{"id"},
			"additionalProperties": false,
		},
		Execute: s.applyChanges,
	}
}

func (s *sessionState) applyChanges(ctx context.Context, args map[string]any) (tool.Result, error) {
	id, _ := args["id"].(string)
	id = strings.TrimSpace(id)
	if id == "" {
		return tool.Result{}, errors.New("id is required")
	}
	var paths []string
	if raw, present := args["paths"]; present && raw != nil {
		list, ok := raw.([]any)
		if !ok {
			return tool.Result{}, errors.New("paths must be an array of strings")
		}
		for _, item := range list {
			path, ok := item.(string)
			if !ok || path == "" {
				return tool.Result{}, errors.New("paths must be an array of non-empty strings")
			}
			paths = append(paths, path)
		}
		if len(paths) == 0 {
			return tool.Result{}, errors.New("paths is empty; omit it to apply all files")
		}
	}
	discard := false
	if raw, present := args["discard"]; present && raw != nil {
		value, ok := raw.(bool)
		if !ok {
			return tool.Result{}, errors.New("discard must be a boolean")
		}
		discard = value
	}
	if discard && len(paths) > 0 {
		return tool.Result{}, errors.New("discard drops all changes; do not combine it with paths")
	}
	preview, ok := args["preview"].(bool)
	if !ok && args["preview"] != nil {
		return tool.Result{}, errors.New("preview must be a boolean")
	}
	if preview && discard {
		return tool.Result{}, errors.New("preview cannot be combined with discard")
	}
	ws := s.parent.workspace
	var checkout *worktree.Checkout
	var err error
	if tk := s.resources.tasks.Get(id); tk != nil {
		checkout, err = worktree.Open(ctx, ws.RootPath, worktree.AgentName(tk.AgentID))
	} else {
		checkout, err = worktree.OpenAgent(ctx, ws.RootPath, id)
	}
	if err != nil {
		return tool.Result{}, err
	}
	defer checkout.Close()
	var applied *worktree.ApplyResult
	if preview {
		var patch []byte
		patch, err = checkout.Diff(ctx, paths...)
		if err == nil {
			if len(patch) == 0 {
				return tool.Text("No changes inside this workspace. Review from the repository root."), nil
			}
			return tool.Text(string(patch)), nil
		}
	} else if discard {
		var count int
		count, err = checkout.DiscardPending(ctx, "")
		if err == nil {
			return tool.Text(fmt.Sprintf("Discarded the changes of agent %s to %s.", id, plural(count, "file"))), nil
		}
	} else {
		applied, err = checkout.Apply(ctx, ws.Root, paths, "")
	}
	if errors.Is(err, worktree.ErrInUse) {
		return tool.Result{}, fmt.Errorf("agent %s is still running. Wait for its report", id)
	}
	if err != nil {
		return tool.Result{}, err
	}

	result := tool.Text(describeApplied(id, applied))
	result.IsError = len(applied.Applied) == 0
	result.Metadata = map[string]any{"workspace_snapshot_complete": applied.Complete}
	if len(applied.Written) > 0 {
		result.Metadata[tool.FileChangesMetadata] = applied.Written
	}
	if applied.RecordError != nil {
		result.Content.AppendText(fmt.Sprintf("\nThe files are written, but the pending changes could not be updated: %v", applied.RecordError))
	}
	return result, nil
}

func describeApplied(id string, result *worktree.ApplyResult) string {
	pending, applied, conflicts := result.Pending, result.Applied, result.Conflicts
	var b strings.Builder
	if len(applied) > 0 {
		fmt.Fprintf(&b, "Applied the changes of agent %s to %s:\n", id, plural(len(applied), "file"))
		for i, path := range applied {
			if i == maxListedChanges {
				fmt.Fprintf(&b, "  and %d more\n", len(applied)-i)
				break
			}
			note := ""
			if !slices.Contains(result.Updated, path) {
				note = " (the same here already)"
			}
			fmt.Fprintf(&b, "  %s%s\n", path, note)
		}
		b.WriteString("Check that the result works together with your own changes.")
	}
	if len(conflicts) > 0 {
		if len(applied) == 0 {
			fmt.Fprintf(&b, "Nothing was applied from agent %s.", id)
		}
		fmt.Fprintf(&b, "\n\nNot applied, still pending (%s):\n", plural(len(conflicts), "file"))
		for _, conflict := range conflicts {
			fmt.Fprintf(&b, "  %s: %s\n", conflict.Path, conflict.Reason)
		}
		fmt.Fprintf(&b, "Review each edit with %s using id %s, preview=true and paths. Resolve conflicts here and check the remaining files before discarding them.", subagent.ApplyToolName, id)
	} else if rest := len(pending.Changes) - len(applied); rest > 0 {
		fmt.Fprintf(&b, "\n%s still pending.", plural(rest, "other file"))
	}
	if pending.Outside > 0 {
		fmt.Fprintf(&b, "\n%s outside this workspace still pending. Review from the repository root.", plural(pending.Outside, "file"))
	}
	return b.String()
}
