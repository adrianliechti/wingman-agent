package server

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"path/filepath"
	"time"

	"github.com/google/uuid"

	"github.com/adrianliechti/wingman-agent/pkg/changes"
	"github.com/adrianliechti/wingman-agent/pkg/code"
	"github.com/adrianliechti/wingman-agent/pkg/code/agent"
	"github.com/adrianliechti/wingman-agent/pkg/vfs"
	"github.com/adrianliechti/wingman-agent/pkg/worktree"
	"github.com/adrianliechti/wingman-agent/server/ahp"
)

// A single-folder server can add only a managed checkout of that repository,
// with the same workspace subdirectory. Opening a window never accepts a path.
type worktreeGrant struct {
	source string
	name   string
	// Only a retry from the originating project may reuse a creation after a lost reply.
	from, attempt, base string
}

type worktreeEntry struct {
	worktree.Worktree
	Description string `json:"description,omitempty"`
	Open        bool   `json:"open,omitempty"`
	Current     bool   `json:"current,omitempty"`
}

type worktreeList struct {
	Origin string          `json:"origin,omitempty"`
	Items  []worktreeEntry `json:"items"`
}

func (s *Server) handleWorktrees(w http.ResponseWriter, r *http.Request) {
	p := s.Project
	list, err := worktree.List(r.Context(), p.dir)
	if err != nil {
		writeGitResult(w, nil, err)
		return
	}
	state, err := changes.ReadState(vfs.Host, p.dir)
	if err != nil {
		writeGitResult(w, nil, err)
		return
	}
	prefix, err := filepath.Rel(state.Root, p.dir)
	if err != nil {
		writeGitResult(w, nil, err)
		return
	}
	result := worktreeList{Origin: p.origin, Items: make([]worktreeEntry, 0, len(list))}
	var descriptions map[string]string
	if b, err := p.backend(code.BuiltinAgentName); err == nil {
		if a, ok := b.agent.(*agent.Agent); ok {
			descriptions = a.WorktreeDescriptions()
		}
	}
	h := p.host
	h.mu.Lock()
	for _, item := range list {
		entry := worktreeEntry{Worktree: item}
		if item.Agent {
			entry.Description = descriptions[item.Name]
		}
		if item.Path != "" {
			entry.Current = item.Path == state.Root
			entry.Open = h.projects[filepath.Join(item.Path, prefix)] != nil
		}
		result.Items = append(result.Items, entry)
	}
	h.mu.Unlock()
	writeJSON(w, result)
}

func jsonAction[T any](run func(context.Context, T) (any, error)) http.HandlerFunc {
	return jsonActionWithin(2*time.Minute, run)
}

func jsonActionWithin[T any](limit time.Duration, run func(context.Context, T) (any, error)) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		data, err := io.ReadAll(http.MaxBytesReader(w, r.Body, gitRequestLimit))
		if err != nil {
			http.Error(w, "invalid request body", http.StatusBadRequest)
			return
		}
		var params T
		if err := decodeGitParams(data, &params); err != nil {
			writeGitResult(w, nil, err)
			return
		}
		ctx, cancel := context.WithTimeout(r.Context(), limit)
		defer cancel()
		result, err := run(ctx, params)
		writeGitResult(w, result, err)
	}
}

type worktreeName struct {
	Name string `json:"name"`
}

type worktreeCreation struct {
	Name    string `json:"name"`
	Base    string `json:"base"`
	Attempt string `json:"attempt,omitempty"`
}

func (s *Server) createWorktree(ctx context.Context, request worktreeCreation) (any, error) {
	if request.Attempt != "" && (len(request.Attempt) != 36 || uuid.Validate(request.Attempt) != nil) {
		return nil, ahp.InvalidParams("invalid worktree creation ID")
	}
	return s.startWorktreeProject(ctx, request.Name, &request)
}

func (s *Server) openWorktree(ctx context.Context, request worktreeName) (any, error) {
	return s.startWorktreeProject(ctx, request.Name, nil)
}

func (s *Server) startWorktreeProject(ctx context.Context, name string, create *worktreeCreation) (any, error) {
	if name == "" {
		return nil, ahp.InvalidParams("a worktree name is required")
	}
	p := s.Project
	h := p.host
	h.projectMu.Lock()
	defer h.projectMu.Unlock()
	c, err := worktree.Open(ctx, p.dir, name)
	if err != nil {
		return nil, err
	}
	defer c.Close()
	if c.Dir == p.dir {
		return nil, errors.New("this is the current worktree")
	}
	grant := worktreeGrant{source: p.dir, name: name}
	if p.origin != "" {
		// All siblings return to the original workspace.
		grant.source = p.origin
	}
	if create != nil && create.Attempt != "" {
		grant.from, grant.attempt, grant.base = p.InstanceID(), create.Attempt, create.Base
	}
	h.mu.Lock()
	other := h.projects[c.Dir]
	h.mu.Unlock()
	if other != nil {
		if create != nil && (grant.attempt == "" || other.checkout == nil || !other.checkout.New || h.worktrees[c.Dir] != grant) {
			return nil, fmt.Errorf("worktree %s already exists", name)
		}
		if err := c.CheckSession(ctx); err != nil {
			return nil, err
		}
		if create != nil {
			state, err := changes.ReadState(vfs.Host, c.Dir)
			if err != nil {
				return nil, err
			}
			if state.Branch != other.checkout.Branch {
				return nil, fmt.Errorf("worktree %s changed branches", name)
			}
		}
	} else {
		var checkout *worktree.Session
		if create == nil {
			checkout, err = worktree.OpenSession(ctx, p.dir, name)
		} else {
			checkout, err = worktree.CreateSession(ctx, p.dir, name, create.Base)
		}
		if err != nil {
			return nil, err
		}
		other, err = h.startProject(checkout.Dir, checkout, grant.source)
		if err != nil {
			return nil, err
		}
		h.worktrees[other.dir] = grant
	}
	return map[string]string{"path": other.dir, "instanceId": other.InstanceID()}, nil
}

// Caller holds projectMu. Revalidate the repository, name and directory when
// re-opening a previously authorized project after idle teardown.
func (h *Host) startWorktree(ctx context.Context, grant worktreeGrant, dir string) (*Project, error) {
	c, err := worktree.Open(ctx, grant.source, grant.name)
	if err != nil {
		return nil, err
	}
	defer c.Close()
	if c.Dir != dir {
		return nil, errors.New("worktree location changed")
	}
	if err := c.CheckSession(ctx); err != nil {
		return nil, err
	}
	checkout, err := worktree.OpenSession(ctx, grant.source, grant.name)
	if err != nil {
		return nil, err
	}
	return h.startProject(dir, checkout, grant.source)
}

type worktreeReview struct {
	Name  string `json:"name"`
	Agent bool   `json:"agent"`
}

func (s *Server) previewWorktree(ctx context.Context, request worktreeReview) (any, error) {
	p := s.Project
	if !request.Agent {
		return worktree.PreviewSession(ctx, p.workspace.Root, request.Name)
	}
	c, err := worktree.OpenAgent(ctx, p.dir, request.Name)
	if err != nil {
		return nil, err
	}
	defer c.Close()
	return c.Preview(ctx, p.workspace.Root)
}

type worktreeApply struct {
	worktreeReview
	Paths    []string `json:"paths"`
	Revision string   `json:"revision"`
}

func (s *Server) applyWorktree(ctx context.Context, request worktreeApply) (any, error) {
	if len(request.Paths) == 0 || request.Revision == "" {
		return nil, ahp.InvalidParams("select files from a current worktree preview")
	}
	p := s.Project
	p.fileWriteMu.Lock()
	defer p.fileWriteMu.Unlock()
	var result *worktree.ApplyResult
	var err error
	if request.Agent {
		c, openErr := worktree.OpenAgent(ctx, p.dir, request.Name)
		if openErr != nil {
			return nil, openErr
		}
		defer c.Close()
		result, err = c.Apply(ctx, p.workspace.Root, request.Paths, request.Revision)
	} else {
		result, err = worktree.ApplySession(ctx, p.workspace.Root, request.Name, request.Paths, request.Revision)
	}
	if err != nil {
		return nil, err
	}
	if len(result.Updated) > 0 {
		p.flushFiles()
		p.refreshChangesets()
	}
	response := struct {
		Applied   []string            `json:"applied"`
		Conflicts []worktree.Conflict `json:"conflicts,omitempty"`
		Warning   string              `json:"warning,omitempty"`
	}{Applied: result.Applied, Conflicts: result.Conflicts}
	if response.Applied == nil {
		response.Applied = []string{}
	}
	if result.RecordError != nil {
		response.Warning = fmt.Sprintf("Files were written but the saved changes could not be updated. %v", result.RecordError)
	}
	return response, nil
}

type worktreeDiscard struct {
	Name string `json:"name"`
	Head string `json:"head"`
}

func (s *Server) discardWorktree(ctx context.Context, request worktreeDiscard) (any, error) {
	if request.Head == "" {
		return nil, ahp.InvalidParams("review the saved work before discarding it")
	}
	c, err := worktree.OpenAgent(ctx, s.Project.dir, request.Name)
	if err != nil {
		return nil, err
	}
	defer c.Close()
	count, err := c.DiscardPending(ctx, request.Head)
	return map[string]int{"discarded": count}, err
}

// There is no force option here. In particular, an old list cannot authorize
// the deletion of newly dirty files or an agent that has just finished.
func (s *Server) removeWorktree(ctx context.Context, request worktreeName) (any, error) {
	h := s.Project.host
	h.projectMu.Lock()
	defer h.projectMu.Unlock()
	c, err := worktree.Open(ctx, s.Project.dir, request.Name)
	if err != nil {
		return nil, err
	}
	defer c.Close()
	h.mu.Lock()
	p := h.projects[c.Dir]
	web := h.web
	h.mu.Unlock()
	if p != nil {
		if p == s.Project || p == web || p.checkout == nil || p.busy() {
			return nil, worktree.ErrInUse
		}
		if err := c.CheckRemoval(ctx); err != nil {
			return nil, err
		}
		h.mu.Lock()
		if p.windowRequests > 0 || h.subscribedLocked(p) {
			h.mu.Unlock()
			return nil, worktree.ErrInUse
		}
		p.detachLocked()
		h.mu.Unlock()
		p.close()
		h.publishAgents()
	}
	if err := worktree.Remove(ctx, s.Project.dir, request.Name, false); err != nil {
		return nil, err
	}
	delete(h.worktrees, c.Dir)
	return map[string]string{"removed": request.Name}, nil
}
