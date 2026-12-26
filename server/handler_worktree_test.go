package server

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/go-git/go-git/v6"
	"github.com/go-git/go-git/v6/plumbing"

	"github.com/adrianliechti/wingman-agent/internal/testenv"
	"github.com/adrianliechti/wingman-agent/pkg/worktree"
)

func worktreeServer(t *testing.T, desktop bool) (*Server, string) {
	t.Helper()
	testenv.WingmanHome(t)
	protocolTestGateway(t)
	t.Setenv("PATH", t.TempDir())
	dir := canonicalPath(t.TempDir())
	writeWorktreeFile(t, dir, "one.txt", "original\n")
	writeWorktreeFile(t, dir, "two.txt", "original\n")
	testenv.InitRepository(t, dir)
	s, err := New(t.Context(), dir, &ServerOptions{NoBrowser: true, Projects: desktop})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(s.Close)
	return s, dir
}

func writeWorktreeFile(t *testing.T, dir, name, contents string) {
	t.Helper()
	if err := os.WriteFile(filepath.Join(dir, name), []byte(contents), 0o644); err != nil {
		t.Fatal(err)
	}
}

func checkWorktreeFile(t *testing.T, dir, name, want string) {
	t.Helper()
	data, err := os.ReadFile(filepath.Join(dir, name))
	if err != nil || string(data) != want {
		t.Fatalf("%s = %q, %v", name, data, err)
	}
}

func worktreeRequest(t *testing.T, s *Server, instance, action string, params any, code int, result any) {
	t.Helper()
	method := http.MethodPost
	if action == "" {
		method = http.MethodGet
	}
	body, err := json.Marshal(params)
	if err != nil {
		t.Fatal(err)
	}
	rec := windowRequest(t, s, method, "/api/workspace/worktrees"+action, instance, string(body))
	if rec.Code != code {
		t.Fatalf("%s %s: %d, want %d: %s", action, body, rec.Code, code, rec.Body.String())
	}
	if result != nil {
		if err := json.Unmarshal(rec.Body.Bytes(), result); err != nil {
			t.Fatal(err)
		}
	}
}

func TestWorktreeWindow(t *testing.T) {
	for _, desktop := range []bool{false, true} {
		t.Run(fmt.Sprintf("desktop=%v", desktop), func(t *testing.T) {
			s, dir := worktreeServer(t, desktop)
			ctx := t.Context()
			id := s.InstanceID()
			writeWorktreeFile(t, dir, "two.txt", "local edit\n")
			worktreeRequest(t, s, "foreign", "/open", worktreeName{"other"}, 409, nil)
			worktreeRequest(t, s, id, "/open", map[string]string{"name": "bad", "path": t.TempDir()}, 400, nil)
			worktreeRequest(t, s, id, "/open", worktreeName{"../bad"}, 409, nil)
			worktreeRequest(t, s, id, "/open", worktreeName{}, 400, nil)
			var window struct{ Path string }
			worktreeRequest(t, s, id, "/open", worktreeName{"topic"}, 200, &window)
			linked := windowOpen(t, s, window.Path)
			if linked.InstanceID == id || linked.Host != s.Project.host.id {
				t.Fatalf("window: %+v", linked)
			}
			checkWorktreeFile(t, linked.Path, "two.txt", "original\n")
			if _, err := worktree.OpenSession(ctx, dir, "topic"); !errors.Is(err, worktree.ErrInUse) {
				t.Fatalf("checkout not locked: %v", err)
			}
			var list worktreeList
			worktreeRequest(t, s, linked.InstanceID, "", nil, 200, &list)
			if list.Origin != dir || len(list.Items) != 1 || !list.Items[0].Current || !list.Items[0].Open || list.Items[0].Branch != "wingman/topic" {
				t.Fatalf("list: %+v", list)
			}
			worktreeRequest(t, s, linked.InstanceID, "/remove", worktreeName{"topic"}, 409, nil)
			if !desktop {
				for _, path := range []string{t.TempDir(), filepath.Join(linked.Path, ".git"), filepath.Dir(linked.Path)} {
					if rec := windowRequest(t, s, http.MethodGet, "/api/workspace?project="+url.QueryEscape(path), "", ""); rec.Code != 403 {
						t.Fatalf("opened %q: %d", path, rec.Code)
					}
				}
			}
			writeWorktreeFile(t, linked.Path, "one.txt", "committed\n")
			testenv.CommitAll(t, linked.Path, "change")
			writeWorktreeFile(t, linked.Path, "new.txt", "uncommitted\n")
			var preview worktree.Preview
			target := worktreeReview{Name: "topic"}
			worktreeRequest(t, s, id, "/preview", target, 200, &preview)
			if len(preview.Files) != 2 {
				t.Fatalf("review: %+v", preview)
			}
			apply := worktreeApply{worktreeReview: target, Paths: []string{"one.txt"}, Revision: preview.Revision}
			writeWorktreeFile(t, linked.Path, "one.txt", "changed again\n")
			worktreeRequest(t, s, id, "/apply", apply, 409, nil)
			checkWorktreeFile(t, dir, "one.txt", "original\n")
			worktreeRequest(t, s, id, "/preview", target, 200, &preview)
			apply.Revision = preview.Revision
			worktreeRequest(t, s, id, "/apply", apply, 200, nil)
			checkWorktreeFile(t, dir, "one.txt", "changed again\n")
			checkWorktreeFile(t, dir, "two.txt", "local edit\n")
			checkWorktreeFile(t, linked.Path, "new.txt", "uncommitted\n")
			if _, err := os.Stat(filepath.Join(dir, "new.txt")); !os.IsNotExist(err) {
				t.Fatal("copied unchecked file")
			}
			// The scoped project can reopen an idle window, but cannot delete dirty files.
			s.Project.host.closeIdle(time.Nanosecond)
			reopened := windowOpen(t, s, window.Path)
			if reopened.InstanceID == linked.InstanceID {
				t.Fatal("idle project was not reopened")
			}
			worktreeRequest(t, s, id, "/remove", worktreeName{"topic"}, 409, nil)
			checkWorktreeFile(t, linked.Path, "new.txt", "uncommitted\n")
			if after := windowOpen(t, s, window.Path); after.InstanceID != reopened.InstanceID {
				t.Fatal("refusing removal also closed the dirty project")
			}
			saved := testenv.CommitAll(t, linked.Path, "save")
			worktreeRequest(t, s, id, "/remove", worktreeName{"topic"}, 200, nil)
			if _, err := os.Stat(window.Path); !os.IsNotExist(err) {
				t.Fatalf("worktree still present: %v", err)
			}
			repo, err := git.PlainOpen(dir)
			if err != nil {
				t.Fatal(err)
			}
			defer repo.Close()
			if got, err := repo.Reference(plumbing.NewBranchReferenceName("wingman/topic"), false); err != nil || got.Hash() != saved {
				t.Fatalf("lost branch: %v, %v", got, err)
			}
		})
	}
}

func TestWorktreeWindowChecksRepositoryOnReuse(t *testing.T) {
	s, dir := worktreeServer(t, true)
	other := filepath.Join(t.TempDir(), filepath.Base(dir))
	if err := os.Mkdir(other, 0o755); err != nil {
		t.Fatal(err)
	}
	testenv.InitRepository(t, other)
	window := windowOpen(t, s, other)
	var linked struct{ Path string }
	worktreeRequest(t, s, s.InstanceID(), "/open", worktreeName{"topic"}, 200, &linked)
	original := windowOpen(t, s, linked.Path)
	worktreeRequest(t, s, window.InstanceID, "/open", worktreeName{"topic"}, 409, nil)
	worktreeRequest(t, s, window.InstanceID, "/preview", worktreeReview{Name: "topic"}, 409, nil)
	worktreeRequest(t, s, window.InstanceID, "/remove", worktreeName{"topic"}, 409, nil)
	if after := windowOpen(t, s, linked.Path); after.InstanceID != original.InstanceID {
		t.Fatal("the other repository closed the original project")
	}
}

func TestWorktreeReviewAPI(t *testing.T) {
	s, dir := worktreeServer(t, false)
	ctx := t.Context()
	id := s.InstanceID()
	c, err := worktree.Open(ctx, dir, "abcd1234-7777")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := c.Create(ctx); err != nil {
		t.Fatal(err)
	}
	writeWorktreeFile(t, c.Dir, "one.txt", "agent\n")
	writeWorktreeFile(t, c.Dir, "two.txt", "agent\n")
	target := worktreeReview{Name: c.ID, Agent: true}
	worktreeRequest(t, s, id, "/preview", target, 409, nil)
	if _, err := c.Collect(ctx); err != nil {
		t.Fatal(err)
	}
	worktreeRequest(t, s, id, "/open", worktreeName{c.ID}, 409, nil)
	worktreeRequest(t, s, id, "/remove", worktreeName{c.ID}, 409, nil)
	worktreeRequest(t, s, id, "/remove", map[string]any{"name": c.ID, "force": true}, 400, nil)
	worktreeRequest(t, s, id, "/discard", worktreeDiscard{Name: c.ID}, 400, nil)
	var preview worktree.Preview
	worktreeRequest(t, s, id, "/preview", target, 200, &preview)
	if len(preview.Files) != 2 || preview.Files[0].After != "agent\n" {
		t.Fatalf("review: %+v", preview)
	}
	apply := worktreeApply{worktreeReview: target, Paths: []string{"one.txt", "./one.txt"}}
	worktreeRequest(t, s, id, "/apply", apply, 400, nil)
	apply.Revision = preview.Revision
	writeWorktreeFile(t, dir, "two.txt", "user\n")
	worktreeRequest(t, s, id, "/apply", apply, 409, nil)
	checkWorktreeFile(t, dir, "one.txt", "original\n")
	worktreeRequest(t, s, id, "/preview", target, 200, &preview)
	if !strings.Contains(preview.Files[1].Conflict, "same lines") {
		t.Fatalf("conflict: %+v", preview)
	}
	apply.Revision = preview.Revision
	var result struct{ Applied []string }
	worktreeRequest(t, s, id, "/apply", apply, 200, &result)
	if len(result.Applied) != 1 || result.Applied[0] != "one.txt" {
		t.Fatalf("apply: %+v", result)
	}
	worktreeRequest(t, s, id, "/discard", worktreeDiscard{Name: c.ID, Head: preview.Head}, 409, nil)
	worktreeRequest(t, s, id, "/preview", target, 200, &preview)
	if len(preview.Files) != 1 || preview.Files[0].Path != "two.txt" {
		t.Fatalf("pending: %+v", preview)
	}
	worktreeRequest(t, s, id, "/discard", worktreeDiscard{Name: c.ID, Head: preview.Head}, 200, nil)
	checkWorktreeFile(t, dir, "one.txt", "agent\n")
	checkWorktreeFile(t, dir, "two.txt", "user\n")
	var list worktreeList
	worktreeRequest(t, s, id, "", nil, 200, &list)
	if len(list.Items) != 0 {
		t.Fatalf("list: %+v", list)
	}
}

func TestWorktreeDesktopRestoresWindow(t *testing.T) {
	ctx := t.Context()
	s, dir := worktreeServer(t, true)
	var linked struct{ Path string }
	worktreeRequest(t, s, s.InstanceID(), "/open", worktreeName{"restored"}, 200, &linked)
	s.Close()

	web, err := New(ctx, dir, &ServerOptions{NoBrowser: true})
	if err != nil {
		t.Fatal(err)
	}
	defer web.Close()
	if rec := windowRequest(t, web, http.MethodGet, "/api/workspace?project="+url.QueryEscape(linked.Path), "", ""); rec.Code != 403 {
		t.Fatalf("single-folder server adopted a restored path: %d", rec.Code)
	}

	for _, start := range []string{dir, linked.Path} {
		desktop, err := New(ctx, start, &ServerOptions{NoBrowser: true, Projects: true})
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(desktop.Close)
		current := windowOpen(t, desktop, linked.Path)
		var list worktreeList
		worktreeRequest(t, desktop, current.InstanceID, "", nil, 200, &list)
		if list.Origin != dir || len(list.Items) != 1 || !list.Items[0].Current || !list.Items[0].InUse {
			t.Fatalf("did not restore the workspace: %+v", list)
		}
		if err := worktree.Remove(ctx, dir, "restored", true); !errors.Is(err, worktree.ErrInUse) {
			t.Fatalf("restored worktree was not locked: %v", err)
		}
		desktop.Close()
	}
}
