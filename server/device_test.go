package server

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/adrianliechti/wingman-agent/internal/testenv"
	"github.com/adrianliechti/wingman-agent/pkg/device"
	types "github.com/microsoft/agent-host-protocol/clients/go/ahptypes"
)

// deviceTestPair returns two computers of one group with their own state.
func deviceTestPair(t *testing.T) (home, office *device.Device) {
	t.Helper()
	relay := device.NewRelay()
	front := httptest.NewServer(relay)
	t.Cleanup(func() { relay.Close(); front.Close() })
	password := device.NewPassword()
	homeDir := testenv.WingmanHome(t)
	home, err := device.Join(t.Context(), front.URL, password, "home", device.Control)
	if err != nil {
		t.Fatal(err)
	}
	testenv.WingmanHome(t)
	if office, err = device.Join(t.Context(), front.URL, password, "office", device.Control); err != nil {
		t.Fatal(err)
	}
	t.Setenv("WINGMAN_HOME", homeDir)
	return home, office
}

func TestSessionIsSharedWithAnotherDevice(t *testing.T) {
	home, office := deviceTestPair(t)
	protocolTestGateway(t)
	root := canonicalPath(t.TempDir())
	_, project := hostTestProject(t, root, "a")
	host, endpoint := hostTestStart(t, root, "local-token")

	ctx, cancel := context.WithCancel(context.Background())
	online, served := make(chan struct{}, 1), make(chan error, 1)
	go func() {
		served <- home.Serve(ctx, host.DeviceHandler(), func(err error) {
			if err == nil {
				online <- struct{}{}
			}
		})
	}()
	t.Cleanup(func() {
		cancel()
		if err := <-served; err != nil {
			t.Error(err)
		}
	})
	select {
	case <-online:
	case <-time.After(10 * time.Second):
		t.Fatal("the home computer did not reach the relay")
	}
	devices, err := office.NewClient(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(devices.Close)
	handler, err := remoteHostHandler("office-token", device.URL(home.ID), devices.Transport())
	if err != nil {
		t.Fatal(err)
	}
	proxy := httptest.NewServer(handler)
	t.Cleanup(proxy.Close)

	atHome := protocolTestClient(t, endpoint+"?tkn=local-token", "home-window")
	session := hostTestSession(t, atHome, "ahp-session:/shared", project)
	homeChat, homeSub := subscribeChat(t, atHome, *session.DefaultChat)

	atOffice := protocolTestClient(t, "ws"+strings.TrimPrefix(proxy.URL, "http")+"/ahp?tkn=office-token", "office-window")
	var list types.ListSessionsResult
	if err := atOffice.Request(t.Context(), "listSessions", types.ListSessionsParams{Channel: types.RootResourceURI}, &list); err != nil {
		t.Fatal(err)
	}
	if len(list.Items) != 1 || list.Items[0].Resource != "ahp-session:/shared" {
		t.Fatalf("the office sees %+v", list.Items)
	}
	officeChat, officeSub := subscribeChat(t, atOffice, *session.DefaultChat)
	send(t, atOffice, officeChat.Resource, "from-the-office", 1)
	complete := func(e types.ActionEnvelope) bool {
		_, ok := e.Action.Value.(*types.ChatTurnCompleteAction)
		return ok
	}
	until(t, homeChat, homeSub, complete)
	until(t, officeChat, officeSub, complete)
	if len(homeChat.Turns) != 1 || len(officeChat.Turns) != 1 || homeChat.Turns[0].Id != "from-the-office" {
		t.Fatalf("turns at home %+v, at the office %+v", homeChat.Turns, officeChat.Turns)
	}

	for name, attempt := range map[string]struct {
		change func(*http.Request)
		status int
	}{
		"another website":  {func(r *http.Request) { r.Header.Set("Origin", "https://evil.example.com") }, http.StatusForbidden},
		"a rebound domain": {func(r *http.Request) { r.Host = "evil.example.com" }, http.StatusForbidden},
		"no token":         {func(r *http.Request) { r.URL.RawQuery = "" }, http.StatusUnauthorized},
		"no WebSocket":     {func(*http.Request) {}, http.StatusUpgradeRequired},
	} {
		request, _ := http.NewRequest(http.MethodGet, proxy.URL+"/ahp?tkn=office-token", nil)
		attempt.change(request)
		response, err := http.DefaultClient.Do(request)
		if err != nil || response.StatusCode != attempt.status {
			t.Errorf("%s reached the other device: %v %v", name, response, err)
		} else if name == "no WebSocket" && !strings.HasPrefix(response.Header.Get("Content-Security-Policy"), "sandbox") {
			t.Errorf("the other device can show a page here: %v", response.Header)
		}
	}
}
