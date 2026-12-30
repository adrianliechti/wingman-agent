package copilot

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"github.com/adrianliechti/wingman-agent/pkg/acp"
	"github.com/adrianliechti/wingman-agent/pkg/acp/internal/acptest"
)

func TestMain(m *testing.M) { os.Exit(acptest.Main(m)) }

// TestCopilotHelper is the CLI: `copilot login` leaves a file, without which
// `copilot --acp` is signed out.
func TestCopilotHelper(t *testing.T) {
	if os.Getenv("COPILOT_CONTRACT_HELPER") != "1" {
		return
	}
	login := os.Getenv("COPILOT_LOGIN_FILE")
	if slices.Contains(os.Args, "login") {
		if os.Getenv("COPILOT_LOGIN_FAILS") != "" {
			_, _ = os.Stderr.WriteString("Open https://example.com/once\nThe login was declined\n")
			os.Exit(1)
		}
		_ = os.WriteFile(login, nil, 0o600)
		os.Exit(0)
	}
	(&acptest.V1Agent{Copilot: true, Login: login, Dir: os.Getenv("COPILOT_DIR")}).Serve()
	os.Exit(0)
}

func newAgent(t *testing.T, extra ...string) (*Agent, string) {
	t.Helper()
	path, _, env := acptest.CommandHelper(t, "TestCopilotHelper", "COPILOT_CONTRACT_HELPER")
	login := filepath.Join(t.TempDir(), "login")
	env = append(env, "COPILOT_LOGIN_FILE="+login, "COPILOT_DIR="+t.TempDir())
	return New(Options{Path: path, Env: append(env, extra...)}), login
}

func TestACPContract(t *testing.T) {
	acptest.Run(t, func(t *testing.T) acptest.Agent {
		a, login := newAgent(t)
		if err := os.WriteFile(login, nil, 0o600); err != nil {
			t.Fatal(err)
		}
		return a
	})
}

type client struct{}

func (client) SessionUpdate(context.Context, acp.SessionNotification) error { return nil }
func (client) RequestPermission(context.Context, acp.RequestPermissionRequest) (acp.RequestPermissionResponse, error) {
	return acp.RequestPermissionResponse{}, acp.NewMethodNotFound("session/request_permission")
}
func (client) CreateElicitation(context.Context, acp.CreateElicitationRequest) (acp.CreateElicitationResponse, error) {
	return acp.CreateElicitationResponse{}, acp.NewMethodNotFound("elicitation/create")
}

func connect(t *testing.T, a *Agent) (context.Context, *acp.ClientSideConnection) {
	t.Helper()
	conn := acptest.Connect(t, a, client{})
	ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
	t.Cleanup(cancel)
	init, err := conn.Initialize(ctx, acp.InitializeRequest{Info: acp.Implementation{Name: "test", Version: "1"}})
	if err != nil {
		t.Fatal(err)
	}
	if len(init.AuthMethods) != 1 || init.AuthMethods[0].Agent == nil || init.Capabilities.Auth == nil || init.Capabilities.Auth.Status == nil {
		t.Fatalf("initialize = %+v", init)
	}
	return ctx, conn
}

func TestLogin(t *testing.T) {
	a, login := newAgent(t)
	ctx, conn := connect(t, a)
	state := func() acp.AuthState {
		status, err := conn.AuthStatus(ctx, acp.AuthStatusRequest{})
		if err != nil {
			t.Fatal(err)
		}
		return status.State
	}
	if got := state(); got != acp.AuthStateUnauthenticated {
		t.Fatalf("state before the login = %q", got)
	}
	request := acp.NewSessionRequest{Cwd: t.TempDir()}
	if _, err := conn.NewSession(ctx, request); err == nil {
		t.Fatal("a session opened without a login")
	}
	if _, err := os.Stat(login); err == nil {
		t.Fatal("the login ran by itself")
	}
	if _, err := conn.Login(ctx, acp.LoginRequest{MethodId: loginMethod}); err != nil {
		t.Fatal(err)
	}
	if got := state(); got != acp.AuthStateAuthenticated {
		t.Fatalf("state after the login = %q", got)
	}
	if _, err := conn.NewSession(ctx, request); err != nil {
		t.Fatal(err)
	}
}

func TestAFailedLoginSaysWhy(t *testing.T) {
	a, _ := newAgent(t, "COPILOT_LOGIN_FAILS=1")
	ctx, conn := connect(t, a)
	_, err := conn.Login(ctx, acp.LoginRequest{MethodId: loginMethod})
	if failed, ok := errors.AsType[*acp.RequestError](err); !ok || failed.Code != acp.CodeAuthRequired || failed.Message != "copilot login: The login was declined" {
		t.Fatalf("login = %v", err)
	}
}
