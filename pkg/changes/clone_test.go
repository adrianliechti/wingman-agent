package changes

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"sync/atomic"
	"testing"

	"github.com/adrianliechti/wingman-agent/internal/testenv"
	"github.com/adrianliechti/wingman-agent/pkg/vfs"

	"github.com/go-git/go-billy/v6/osfs"
	"github.com/go-git/go-git/v6"
	"github.com/go-git/go-git/v6/backend"
	"github.com/go-git/go-git/v6/plumbing"
	"github.com/go-git/go-git/v6/plumbing/transport"
)

func TestRemotesAskForLoginOnDemand(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("the credential helper is a POSIX script")
	}
	source := t.TempDir()
	testenv.InitRepository(t, source)
	if err := os.WriteFile(filepath.Join(source, "run.sh"), []byte("#!/bin/sh\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	testenv.CommitAll(t, source, "second")

	var private atomic.Bool
	repositories := backend.New(transport.NewFilesystemLoader(osfs.New(source), false))
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if name, password, _ := r.BasicAuth(); private.Load() && (name != "me" || password != "secret") {
			w.Header().Set("WWW-Authenticate", "Basic")
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		repositories.ServeHTTP(w, r)
	}))
	defer server.Close()

	// The helper leaves a mark when it is asked.
	home := t.TempDir()
	asked := filepath.Join(home, "asked")
	helper := func(answer string) {
		t.Helper()
		script := "#!/bin/sh\ntouch '" + asked + "'\nprintf '" + answer + "'\n"
		if err := os.WriteFile(filepath.Join(home, "helper"), []byte(script), 0o700); err != nil {
			t.Fatal(err)
		}
	}
	settings := filepath.Join(home, "gitconfig")
	if err := os.WriteFile(settings, []byte("[credential]\n\thelper = "+filepath.Join(home, "helper")+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("GIT_CONFIG_GLOBAL", settings)
	t.Setenv("GIT_CONFIG_NOSYSTEM", "1")
	helper(`username=me\npassword=secret\n\n`)

	dir := filepath.Join(t.TempDir(), "public")
	if err := Clone(t.Context(), server.URL+"/", dir); err != nil {
		t.Fatal(err)
	}
	if info, err := os.Stat(filepath.Join(dir, "run.sh")); err != nil || info.Mode().Perm()&0o100 == 0 {
		t.Errorf("executable file = %v, %v", info, err)
	}
	if !onlyNewest(t, dir) {
		t.Error("fetched older commits too")
	}
	if _, err := os.Stat(asked); err == nil {
		t.Error("asked for a login that the server did not want")
	}

	private.Store(true)
	dir = filepath.Join(t.TempDir(), "private")
	if err := Clone(t.Context(), server.URL+"/", dir); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(dir, "run.sh")); err != nil {
		t.Error(err)
	}
	manager := New(vfs.Host, dir)
	defer manager.Close()
	if _, err := manager.Pull(t.Context()); err != nil {
		t.Errorf("pull: %v", err)
	}
	if _, err := manager.Push(t.Context()); err != nil {
		t.Errorf("push: %v", err)
	}

	for _, answer := range []string{`username=me\npassword=wrong\n\n`, ""} {
		helper(answer)
		dir = filepath.Join(t.TempDir(), "refused")
		if err := Clone(t.Context(), server.URL+"/", dir); !errors.Is(err, transport.ErrAuthenticationRequired) {
			t.Errorf("login %q = %v", answer, err)
		}
		if _, err := os.Lstat(dir); !errors.Is(err, os.ErrNotExist) {
			t.Errorf("a refused clone left files: %v", err)
		}
	}

	canceled, cancel := context.WithCancel(t.Context())
	cancel()
	if err := Clone(canceled, server.URL+"/", dir); !errors.Is(err, context.Canceled) {
		t.Errorf("canceled = %v", err)
	}
}

// onlyNewest reports whether the history ends at the commit that is checked out.
func onlyNewest(t *testing.T, dir string) bool {
	t.Helper()
	repo, err := git.PlainOpen(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer repo.Close()
	head, err := repo.Head()
	if err != nil {
		t.Fatal(err)
	}
	commit, err := repo.CommitObject(head.Hash())
	if err != nil {
		t.Fatal(err)
	}
	return commit.Message == "second" && errors.Is(repo.Storer.HasEncodedObject(commit.ParentHashes[0]), plumbing.ErrObjectNotFound)
}
