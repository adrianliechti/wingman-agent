package mcp

import (
	"context"
	"errors"
	"path/filepath"
	"testing"
	"time"

	"golang.org/x/oauth2"
)

func TestUnusableClientTokenDoesNotShadowLaterLogin(t *testing.T) {
	for name, token := range map[string]*oauth2.Token{
		"refused": {AccessToken: "bad", TokenType: "Bearer"},
		"expired": {AccessToken: "bad", TokenType: "Bearer", Expiry: time.Now().Add(-time.Hour)},
	} {
		t.Run(name, func(t *testing.T) {
			as := newFakeAuthServer(t)
			server := ServerConfig{URL: newProtectedServer(t, as)}
			ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
			defer cancel()

			manager := NewManager(&Config{Servers: map[string]ServerConfig{"protected": server}})
			manager.Credentials = NewCredentialStore(filepath.Join(t.TempDir(), "creds.json"))
			defer manager.Close()

			manager.SetToken("protected", token)
			if err := manager.Connect(ctx); !errors.Is(err, ErrLoginRequired) {
				t.Fatalf("connect = %v, want a login", err)
			}
			if manager.LoginRequirement("protected") == nil {
				t.Fatal("the server's challenge was not recorded")
			}

			result, err := Login(ctx, server, LoginOptions{Store: manager.Credentials, CallbackPort: freePort(t), OpenURL: followRedirect(t)})
			if err != nil {
				t.Fatal(err)
			}
			result.Session.Close()
			if err := manager.Connect(ctx); err != nil {
				t.Fatal(err)
			}
			if manager.Session("protected") == nil {
				t.Fatal("not connected after the login")
			}
		})
	}
}
