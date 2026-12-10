package mcp

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"
)

const (
	testServerEnv  = "WINGMAN_MCP_TEST_SERVER"
	testStartsEnv  = "WINGMAN_MCP_TEST_STARTS"
	testPIDFileEnv = "WINGMAN_MCP_TEST_PIDFILE"
)

func TestMain(m *testing.M) {
	if mode := os.Getenv(testServerEnv); mode != "" {
		serveTestServer(mode)
		os.Exit(0)
	}
	os.Exit(m.Run())
}

// serveTestServer stands in for stdio servers that predate server/discover.
func serveTestServer(mode string) {
	if path := os.Getenv(testStartsEnv); path != "" {
		if f, err := os.OpenFile(path, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600); err == nil {
			fmt.Fprintln(f, os.Getpid())
			f.Close()
		}
	}
	if mode == "launcher" {
		self, _ := os.Executable()
		child := exec.Command(self)
		child.Env = append(os.Environ(), testServerEnv+"=stubborn", testStartsEnv+"=")
		child.Stdin, child.Stdout = os.Stdin, os.Stdout
		if err := child.Start(); err != nil {
			os.Exit(1)
		}
		_ = os.WriteFile(os.Getenv(testPIDFileEnv), []byte(fmt.Sprint(child.Process.Pid)), 0o600)
		return
	}
	if mode == "stubborn" {
		signal.Ignore(syscall.SIGTERM)
		defer time.Sleep(time.Hour)
	}
	if mode == "slow" {
		time.Sleep(discoverTimeout + time.Second)
	}

	dec := json.NewDecoder(os.Stdin)
	enc := json.NewEncoder(os.Stdout)
	first := true
	var late any
	for {
		var msg struct {
			ID     any    `json:"id"`
			Method string `json:"method"`
			Params struct {
				Name string `json:"name"`
			} `json:"params"`
		}
		if dec.Decode(&msg) != nil {
			return
		}
		isFirst := first
		first = false
		if msg.ID == nil {
			continue
		}
		reply := func(key string, value any) {
			_ = enc.Encode(map[string]any{"jsonrpc": "2.0", "id": msg.ID, key: value})
		}
		notFound := map[string]any{"code": -32601, "message": "method not found"}
		switch msg.Method {
		case "server/discover":
			switch mode {
			case "silent":
			case "late":
				late = msg.ID
			case "exit":
				os.Exit(0)
			default:
				reply("error", notFound)
			}
		case "initialize":
			if mode == "rejectlate" && !isFirst {
				reply("error", map[string]any{"code": -32600, "message": "initialize must be the first request"})
				continue
			}
			if late != nil {
				_ = enc.Encode(map[string]any{"jsonrpc": "2.0", "id": late, "error": notFound})
				late = nil
			}
			reply("result", map[string]any{
				"protocolVersion": "2025-06-18",
				"capabilities":    map[string]any{"tools": map[string]any{}},
				"serverInfo":      map[string]any{"name": "legacy", "version": "1"},
			})
		case "tools/list":
			reply("result", map[string]any{"tools": []any{
				map[string]any{"name": "ping", "inputSchema": map[string]any{"type": "object"}},
			}})
		case "tools/call":
			if msg.Params.Name == "crash" {
				os.Exit(1)
			}
			reply("result", map[string]any{"content": []any{map[string]any{"type": "text", "text": "pong"}}})
		default:
			reply("error", notFound)
		}
	}
}

func testServer(t *testing.T, mode string) (ServerConfig, func() int) {
	t.Helper()
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	starts := filepath.Join(t.TempDir(), "starts")
	// The race detector otherwise holds every helper for a second at exit.
	server := ServerConfig{Command: self, Env: map[string]string{testServerEnv: mode, testStartsEnv: starts, "GORACE": "atexit_sleep_ms=0"}}
	return server, func() int {
		data, _ := os.ReadFile(starts)
		return strings.Count(string(data), "\n")
	}
}

func TestStdioLegacyServersConnect(t *testing.T) {
	for mode, wantStarts := range map[string]int{
		"legacy":     1,
		"silent":     1,
		"late":       1,
		"slow":       1,
		"exit":       2,
		"rejectlate": 2,
	} {
		t.Run(mode, func(t *testing.T) {
			t.Parallel()
			server, starts := testServer(t, mode)
			manager := NewManager(&Config{Servers: map[string]ServerConfig{"legacy": server}})
			defer manager.Close()

			ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
			defer cancel()
			if err := manager.Connect(ctx); err != nil {
				t.Fatal(err)
			}
			tools, err := manager.ListTools(ctx, "legacy")
			if err != nil || len(tools) != 1 {
				t.Fatalf("tools = %v, err = %v", tools, err)
			}
			if got := starts(); got != wantStarts {
				t.Errorf("server started %d times, want %d", got, wantStarts)
			}
			if status := manager.Status("legacy"); status.State != StateConnected || status.ConnectDuration <= 0 {
				t.Errorf("status = %+v", status)
			}
		})
	}
}

func TestStdioCrashReconnectsOnNextCall(t *testing.T) {
	server, starts := testServer(t, "legacy")
	manager := NewManager(&Config{Servers: map[string]ServerConfig{"legacy": server}})
	defer manager.Close()
	changed := make(chan string, 1)
	manager.SetToolListChangedHandler(func(name string) { changed <- name })

	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	if err := manager.Connect(ctx); err != nil {
		t.Fatal(err)
	}
	if _, err := manager.CallTool(ctx, "legacy", callParams("crash")); err == nil {
		t.Fatal("crashing call succeeded")
	}
	for manager.Session("legacy") != nil {
		if ctx.Err() != nil {
			t.Fatal("ended session was kept")
		}
		time.Sleep(10 * time.Millisecond)
	}
	if status := manager.Status("legacy"); status.State != StateDisconnected {
		t.Fatalf("status after crash = %+v", status)
	}

	result, err := manager.CallTool(ctx, "legacy", callParams("ping"))
	if err != nil || result.IsError {
		t.Fatalf("call after crash: %+v, %v", result, err)
	}
	if got := starts(); got != 2 {
		t.Fatalf("server started %d times, want 2", got)
	}
	select {
	case name := <-changed:
		if name != "legacy" {
			t.Fatalf("tool refresh for %q", name)
		}
	case <-ctx.Done():
		t.Fatal("reconnect did not ask for the tools again")
	}
}

func TestCloseEndsWhatAnExitedLauncherLeftBehind(t *testing.T) {
	servers := map[string]ServerConfig{}
	pidFiles := map[string]string{}
	for _, name := range []string{"first", "second"} {
		server, _ := testServer(t, "launcher")
		pidFiles[name] = filepath.Join(t.TempDir(), "pid")
		server.Env[testPIDFileEnv] = pidFiles[name]
		servers[name] = server
	}
	manager := NewManager(&Config{Servers: servers})
	defer manager.Close()

	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	if err := manager.Connect(ctx); err != nil {
		t.Fatal(err)
	}
	var pids []int
	for name, path := range pidFiles {
		if _, err := manager.ListTools(ctx, name); err != nil {
			t.Fatalf("%s served nothing once its launcher exited: %v", name, err)
		}
		data, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		pid, err := strconv.Atoi(string(data))
		if err != nil {
			t.Fatal(err)
		}
		pids = append(pids, pid)
	}
	t.Cleanup(func() {
		for _, pid := range pids {
			if process, err := os.FindProcess(pid); err == nil {
				_ = process.Kill()
			}
		}
	})

	start := time.Now()
	manager.Close()
	// Each server ignores end of input and SIGTERM; one after the other would take twice as long.
	if took := time.Since(start); took > stdioExitGrace+stdioTermGrace+stdioKillGrace+time.Second {
		t.Errorf("close took %s", took)
	}
	for _, pid := range pids {
		for processExists(pid) {
			if ctx.Err() != nil {
				t.Fatalf("server process %d outlived close", pid)
			}
			time.Sleep(10 * time.Millisecond)
		}
	}
}
