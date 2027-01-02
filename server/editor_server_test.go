package server

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"github.com/go-chi/chi/v5"

	"github.com/adrianliechti/wingman-agent/pkg/code"
	"github.com/adrianliechti/wingman-agent/pkg/vfs"
)

func newEditorTestServer(t *testing.T, root string) *Server {
	t.Helper()
	workspace, err := code.NewWorkspace(vfs.Host, root)
	if err != nil {
		t.Fatal(err)
	}
	workspace.WarmUp()
	t.Cleanup(workspace.Close)
	ctx, cancel := context.WithCancel(t.Context())
	server := &Server{Project: &Project{workspace: workspace, ctx: ctx, cancel: cancel, scope: workspaceScope(root)}}
	server.Project = webProject(server, root)
	t.Cleanup(server.Close)
	router := chi.NewRouter()
	server.registerRoutes(router)
	server.mux = router
	server.handler = router
	return server
}

func newWorkspaceTestApp(t *testing.T, files map[string]string) (*Server, string) {
	t.Helper()
	t.Setenv("WINGMAN_URL", "http://localhost:1")
	root := t.TempDir()
	for name, content := range files {
		if err := os.WriteFile(filepath.Join(root, name), []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	app, err := New(context.Background(), root, &ServerOptions{NoBrowser: true})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(app.Close)
	return app, root
}
