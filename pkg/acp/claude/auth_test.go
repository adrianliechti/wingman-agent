package claude

import (
	"context"
	"errors"
	"fmt"
	"os"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/adrianliechti/wingman-agent/pkg/acp"
	"github.com/adrianliechti/wingman-agent/pkg/acp/internal/acptest"
)

func TestParseAuthStatus(t *testing.T) {
	for data, want := range map[string]struct {
		state acp.AuthState
		label string
	}{
		`{"loggedIn":true,"authMethod":"claude.ai","apiProvider":"firstParty","email":"someone@example.org"}`: {acp.AuthStateAuthenticated, "Claude subscription"},
		`{"loggedIn":true,"authMethod":"api_key","apiProvider":"firstParty"}`:                                 {acp.AuthStateAuthenticated, "Anthropic API key"},
		`{"loggedIn":true,"authMethod":"third_party","apiProvider":"bedrock"}`:                                {acp.AuthStateAuthenticated, "bedrock"},
		`{"loggedIn":false,"authMethod":"none","apiProvider":"firstParty"}`:                                   {acp.AuthStateUnauthenticated, ""},
		`{"loggedIn":false,"apiProvider":"bedrock"}`:                                                          {acp.AuthStateUnknown, ""},
		`unknown command`: {acp.AuthStateUnknown, ""},
	} {
		got := parseAuthStatus([]byte(data))
		if got.State != want.state || (want.label == "") != (len(got.Accounts) == 0) {
			t.Errorf("%s: %+v", data, got)
			continue
		}
		if want.label != "" && (got.Accounts[0].Label != want.label || got.Accounts[0].Email != nil) {
			t.Errorf("%s: account %+v", data, got.Accounts[0])
		}
	}
}

// The test binary stands in for the CLI: it is started as `claude auth …`.
func TestLoginRunsTheCLI(t *testing.T) {
	if mode := os.Getenv("WINGMAN_AUTH_HELPER"); mode != "" {
		if !slices.Equal(os.Args[len(os.Args)-3:], []string{"auth", "login", "--console"}) {
			fmt.Println("unexpected arguments", os.Args)
			os.Exit(2)
		}
		fmt.Println("If the browser didn't open, visit:\nhttps://example.org/?state=secret")
		switch mode {
		case "fail":
			fmt.Println("Login failed: denied\nhttps://example.org/?state=secret")
			os.Exit(1)
		case "wait":
			time.Sleep(time.Minute)
		}
		os.Exit(0)
	}
	script, dir, env := acptest.CommandHelper(t, "TestLoginRunsTheCLI", "WINGMAN_AUTH_HELPER_ON")
	login := func(ctx context.Context, mode string) error {
		a := New(Options{Path: script, Cwd: dir, Env: append(slices.Clone(env), "WINGMAN_AUTH_HELPER="+mode)})
		a.modelsLoaded = true
		_, err := a.Login(ctx, acp.LoginRequest{MethodId: loginConsole})
		if a.modelsLoaded != (err != nil) {
			t.Errorf("%s: models loaded = %v after %v", mode, a.modelsLoaded, err)
		}
		return err
	}
	if err := login(t.Context(), "ok"); err != nil {
		t.Fatal(err)
	}
	if err := login(t.Context(), "fail"); err == nil || !strings.Contains(err.Error(), "Login failed: denied") || strings.Contains(err.Error(), "secret") {
		t.Fatalf("failed login = %v", err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), time.Second)
	defer cancel()
	if err := login(ctx, "wait"); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("abandoned login = %v", err)
	}
}

func TestLoginMethods(t *testing.T) {
	a := New(Options{Path: "missing"})
	if len(a.authMethods()) != 2 {
		t.Fatalf("methods = %+v", a.authMethods())
	}
	if _, err := a.Login(t.Context(), acp.LoginRequest{MethodId: "other"}); err == nil {
		t.Fatal("an unknown method was accepted")
	}
	gateway := New(Options{Path: "missing", ExternalAuth: true})
	if len(gateway.authMethods()) != 0 {
		t.Fatal("a gateway launch offers the CLI's own login")
	}
	if _, err := gateway.Login(t.Context(), acp.LoginRequest{MethodId: loginConsole}); err == nil {
		t.Fatal("a gateway launch ran the CLI's own login")
	}
}
