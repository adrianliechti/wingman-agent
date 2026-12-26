package server

import (
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/adrianliechti/wingman-agent/internal/testenv"
	"github.com/adrianliechti/wingman-agent/pkg/code"
	"github.com/adrianliechti/wingman-agent/pkg/fileuri"
	"github.com/google/uuid"
	types "github.com/microsoft/agent-host-protocol/clients/go/ahptypes"
)

func testSessionFolder(t *testing.T) string {
	t.Helper()
	dir, err := NewSessionFolder()
	if err != nil {
		t.Fatal(err)
	}
	return dir
}

func assertGone(t *testing.T, paths ...string) {
	t.Helper()
	for _, path := range paths {
		if _, err := os.Lstat(path); !os.IsNotExist(err) {
			t.Errorf("%s still exists or cannot be checked: %v", path, err)
		}
	}
}

func TestSessionFolderFollowsTheSession(t *testing.T) {
	for _, reopen := range []bool{false, true} {
		t.Run(map[bool]string{false: "delete from list", true: "reopen and delete"}[reopen], func(t *testing.T) {
			testenv.WingmanHome(t)
			protocolTestGateway(t)
			root := canonicalPath(t.TempDir())
			dir := testSessionFolder(t)
			uri := fileuri.FromPath(dir)
			h, endpoint := hostTestStart(t, root, "")
			client := protocolTestClient(t, endpoint, "first")
			session := "ahp-session:/persistent"
			hostTestSession(t, client, session, uri)
			if _, err := claimSessionFolder(dir); err == nil {
				t.Fatal("another host claimed an open session folder")
			}
			path := filepath.Join(dir, "output.txt")
			if err := os.WriteFile(path, []byte("saved"), 0600); err != nil {
				t.Fatal(err)
			}
			_ = client.Shutdown(t.Context())
			hostTestRest(t, h)
			if !listed(t, h, session) {
				t.Fatal("idle session is missing from the list")
			}
			h.Close()

			h, endpoint = hostTestStart(t, root, "")
			client = protocolTestClient(t, endpoint, "next")
			if !listed(t, h, session) {
				t.Fatal("session is missing after restarting the host")
			}
			if reopen {
				a, _, err := h.ensureSession(session)
				if err != nil {
					t.Fatal(err)
				}
				if a.project.dir != dir || a.project.info().DisplayName != sessionFolderName {
					t.Fatalf("reopened in %+v", a.project.info())
				}
			} else if len(h.loaded()) != 0 {
				t.Fatal("listing sessions should not open projects")
			}
			if data, err := os.ReadFile(path); err != nil || string(data) != "saved" {
				t.Fatalf("lost the saved file: %v %q", err, data)
			}
			state := code.ProjectStateDir(dir)
			aliases, _ := aliasDirectory(dir)
			if err := client.Request(t.Context(), "disposeSession", types.DisposeSessionParams{Channel: session}, nil); err != nil {
				t.Fatal(err)
			}
			assertGone(t, dir, dir+".lock", aliases, state)
			if listed(t, h, session) {
				t.Fatal("deleted session still listed")
			}
		})
	}
}

func TestSessionFolderFirstWindowAndForks(t *testing.T) {
	testenv.WingmanHome(t)
	protocolTestGateway(t)
	dir := testSessionFolder(t)
	s, err := New(t.Context(), dir, &ServerOptions{NoBrowser: true, Projects: true})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(s.Close)
	web := httptest.NewServer(s)
	t.Cleanup(web.Close)
	client := protocolTestClient(t, "ws"+strings.TrimPrefix(web.URL, "http")+"/ahp?instance="+s.InstanceID(), "first")
	uri := fileuri.FromPath(dir)
	first, second := "ahp-session:/first", "ahp-session:/second"
	hostTestSession(t, client, first, uri)
	hostTestSession(t, client, second, uri)
	side := "ahp-chat:/first-side"
	if err := client.Request(t.Context(), "createChat", types.CreateChatParams{Channel: first, Chat: side}, nil); err != nil {
		t.Fatal(err)
	}
	if err := client.Request(t.Context(), "disposeChat", types.DisposeChatParams{Channel: side}, nil); err != nil {
		t.Fatal(err)
	}
	if !IsSessionFolder(dir) {
		t.Fatal("deleting a fork removed its parent folder")
	}
	if err := client.Request(t.Context(), "disposeSession", types.DisposeSessionParams{Channel: first}, nil); err != nil {
		t.Fatal(err)
	}
	if !IsSessionFolder(dir) {
		t.Fatal("deleting one session removed the other's folder")
	}
	if err := client.Request(t.Context(), "disposeSession", types.DisposeSessionParams{Channel: second}, nil); err != nil {
		t.Fatal(err)
	}
	assertGone(t, dir, dir+".lock")
	if res := windowRequest(t, s, http.MethodGet, "/", "", ""); res.Code != http.StatusOK {
		t.Fatalf("app inaccessible: %d", res.Code)
	}
	if res := windowRequest(t, s, http.MethodGet, "/api/workspace", s.InstanceID(), ""); res.Code != http.StatusConflict {
		t.Fatalf("stale project is still served: %d", res.Code)
	}
	next := testSessionFolder(t)
	window := windowOpen(t, s, next)
	if window.Path != next {
		t.Fatalf("new session opened %q", window.Path)
	}
	nextClient := protocolTestClient(t, "ws"+strings.TrimPrefix(web.URL, "http")+"/ahp?instance="+window.InstanceID, "next")
	hostTestSession(t, nextClient, "ahp-session:/replacement", fileuri.FromPath(next))
}

func TestSessionFolderLockedBeforeDeletingHistory(t *testing.T) {
	testenv.WingmanHome(t)
	protocolTestGateway(t)
	root := canonicalPath(t.TempDir())
	dir := testSessionFolder(t)
	h, endpoint := hostTestStart(t, root, "")
	client := protocolTestClient(t, endpoint, "owner")
	const session = "ahp-session:/held"
	hostTestSession(t, client, session, fileuri.FromPath(dir))
	other, endpoint := hostTestStart(t, root, "")
	second := protocolTestClient(t, endpoint, "other")
	deleteSession := func() error {
		return second.Request(t.Context(), "disposeSession", types.DisposeSessionParams{Channel: session}, nil)
	}
	if err := deleteSession(); err == nil {
		t.Fatal("deleted a session while another host held its folder")
	}
	aliases, _ := aliasDirectory(dir)
	if !listed(t, other, session) || len(readAliases(aliases)) != 1 {
		t.Fatal("the failed delete removed the session from the list")
	}
	_ = client.Shutdown(t.Context())
	h.Close()
	if err := deleteSession(); err != nil {
		t.Fatal(err)
	}
	assertGone(t, dir, dir+".lock", aliases)
}

func TestSessionFolderOnlyDiscardsUnusedEmptyDraftsOnClose(t *testing.T) {
	testenv.WingmanHome(t)
	protocolTestGateway(t)
	h, err := NewHost(t.Context(), &HostOptions{})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(h.Close)
	unused, draft, saved := testSessionFolder(t), testSessionFolder(t), testSessionFolder(t)
	for _, dir := range []string{unused, draft, saved} {
		if _, err := h.projectAt(dir); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(filepath.Join(draft, "draft.txt"), []byte("keep"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := writeAlias(sessionAlias{Project: saved, Resource: "ahp-session:/saved", Session: "s1", Backend: "wingman"}); err != nil {
		t.Fatal(err)
	}
	h.Close()
	assertGone(t, unused, unused+".lock")
	for _, dir := range []string{draft, saved} {
		if !IsSessionFolder(dir) {
			t.Fatalf("lost %s on close", dir)
		}
	}
}

func TestSessionFolderOwnership(t *testing.T) {
	home := testenv.WingmanHome(t)
	repo := canonicalPath(home)
	if err := os.Mkdir(filepath.Join(repo, ".git"), 0700); err != nil {
		t.Fatal(err)
	}
	dir := testSessionFolder(t)
	state := code.ProjectStateDir(repo)
	if err := os.MkdirAll(state, 0700); err != nil {
		t.Fatal(err)
	}
	if state != code.ProjectStateDir(dir) {
		t.Fatal("test folder should share project state with the repository")
	}
	user := filepath.Join(filepath.Dir(dir), uuid.NewString())
	if err := os.Mkdir(user, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(user, "owned.txt"), nil, 0600); err != nil {
		t.Fatal(err)
	}
	h := newHost(t.Context())
	t.Cleanup(h.Close)
	if err := h.removeSessionFolder(user); err != nil {
		t.Fatal(err)
	}
	if runtime.GOOS != "windows" {
		if err := os.Symlink(user, filepath.Join(dir, "link")); err != nil {
			t.Fatal(err)
		}
	}
	if err := h.removeSessionFolder(dir); err != nil {
		t.Fatal(err)
	}
	assertGone(t, dir, dir+".lock")
	for _, path := range []string{state, filepath.Join(user, "owned.txt")} {
		if _, err := os.Stat(path); err != nil {
			t.Fatal(err)
		}
	}
}

func TestSessionFolderRefusesReplacement(t *testing.T) {
	testenv.WingmanHome(t)
	dir := testSessionFolder(t)
	f, err := claimSessionFolder(dir)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(dir, dir+"-original"); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(dir, 0700); err != nil {
		t.Fatal(err)
	}
	if err := f.close(true); err == nil {
		t.Fatal("accepted a different directory")
	}
	if _, err := os.Stat(dir); err != nil {
		t.Fatal(err)
	}
}

func TestSessionFoldersNeedAPrivateRoot(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("Windows uses the user's profile ACL")
	}
	root := filepath.Join(testenv.WingmanHome(t), "chats")
	if err := os.Mkdir(root, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(root, 0777); err != nil {
		t.Fatal(err)
	}
	if dir, err := NewSessionFolder(); err == nil {
		t.Fatalf("created %s in a shared root", dir)
	}
}

func TestFlagDoesNotSaveASessionDeletedMeanwhile(t *testing.T) {
	testenv.WingmanHome(t)
	protocolTestGateway(t)
	h, err := NewHost(t.Context(), &HostOptions{})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(h.Close)
	dir := canonicalPath(t.TempDir())
	saved := sessionAlias{Resource: "ahp-session:/flagged", Project: dir, Backend: code.BuiltinAgentName, Session: "s1"}
	h.mu.Lock()
	h.rememberAliasLocked(saved)
	h.mu.Unlock()

	h.projectMu.Lock()
	flagged := make(chan bool)
	go func() {
		flagged <- h.flagUnopened(types.DispatchActionParams{Channel: saved.Resource, Action: types.StateAction{Value: &types.SessionIsReadChangedAction{Type: types.ActionTypeSessionIsReadChanged, IsRead: true}}}, types.ActionOrigin{})
	}()
	waitProtocol(t, func() bool {
		h.mu.Lock()
		defer h.mu.Unlock()
		return h.creating[saved.Resource] != nil
	})
	time.Sleep(50 * time.Millisecond) // past its look at what the host saved
	h.mu.Lock()
	h.forgetSessionLocked(saved.Resource)
	h.mu.Unlock()
	h.projectMu.Unlock()

	if <-flagged {
		t.Fatal("the flag of a deleted session was saved")
	}
	h.mu.Lock()
	_, remembered := h.aliases[saved.Resource]
	h.mu.Unlock()
	if remembered {
		t.Fatal("a deleted session came back")
	}
}
