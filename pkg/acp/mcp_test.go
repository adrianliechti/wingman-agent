package acp

import (
	"encoding/json"
	"errors"
	"strings"
	"testing"
)

func TestValidateMCPServers(t *testing.T) {
	stdio := func(name, command string, env ...EnvVariable) McpServer {
		return McpServer{Stdio: &McpServerStdio{Name: name, Command: command, Env: env}}
	}
	http := func(name, url string, headers ...HttpHeader) McpServer {
		return McpServer{Http: &McpServerHttp{Name: name, Url: url, Headers: headers}}
	}
	// A transport this package does not model arrives as raw JSON.
	other := func(transport, name string) McpServer {
		var server McpServer
		data, _ := json.Marshal(map[string]string{"type": transport, "name": name, "url": "https://example.test"})
		if err := json.Unmarshal(data, &server); err != nil {
			t.Fatal(err)
		}
		return server
	}
	local := stdio("local", "server", EnvVariable{Name: "TOKEN", Value: "secret"})
	withHTTP := McpCapabilities{Http: &Capability{}}

	valid := []struct {
		name    string
		servers []McpServer
		caps    McpCapabilities
	}{
		{name: "empty"},
		{name: "stdio", servers: []McpServer{local}},
		{name: "stdio without args and env", servers: []McpServer{stdio("bare", "server")}},
		{name: "http", servers: []McpServer{http("remote", "https://example.test", HttpHeader{Name: "Authorization", Value: "secret"})}, caps: withHTTP},
		{name: "stdio and http", servers: []McpServer{local, http("remote", "https://example.test")}, caps: withHTTP},
	}
	for _, tc := range valid {
		t.Run(tc.name, func(t *testing.T) {
			if err := ValidateMCPServers(tc.servers, tc.caps); err != nil {
				t.Fatal(err)
			}
		})
	}

	invalid := []struct {
		name    string
		servers []McpServer
		caps    McpCapabilities
		want    string
	}{
		{name: "no transport", servers: []McpServer{{}}, want: "exactly one transport"},
		{name: "two transports", servers: []McpServer{{Stdio: local.Stdio, Http: &McpServerHttp{}}}, want: "exactly one transport"},
		{name: "blank name", servers: []McpServer{stdio(" ", "server")}, want: "has no name"},
		{name: "duplicate name", servers: []McpServer{local, local}, want: "duplicate MCP server name"},
		{name: "duplicate name across transports", servers: []McpServer{local, http("local", "https://example.test")}, caps: withHTTP, want: "duplicate MCP server name"},
		{name: "blank command", servers: []McpServer{stdio("local", " ")}, want: "stdio command is required"},
		{name: "blank env name", servers: []McpServer{stdio("local", "server", EnvVariable{Name: " "})}, want: "environment variable name is required"},
		{name: "duplicate env", servers: []McpServer{stdio("local", "server", EnvVariable{Name: "TOKEN"}, EnvVariable{Name: "TOKEN"})}, want: "duplicate environment variable"},
		{name: "http unsupported", servers: []McpServer{http("remote", "https://example.test")}, want: "HTTP transport is not supported"},
		{name: "blank http URL", servers: []McpServer{http("remote", " ")}, caps: withHTTP, want: "HTTP URL is required"},
		{name: "blank header", servers: []McpServer{http("remote", "https://example.test", HttpHeader{Name: " "})}, caps: withHTTP, want: "HTTP header name is required"},
		{name: "duplicate header case insensitive", servers: []McpServer{http("remote", "https://example.test", HttpHeader{Name: "Authorization"}, HttpHeader{Name: "authorization"})}, caps: withHTTP, want: "duplicate HTTP header"},
		// The protocol has no other transports. One a client sends anyway is
		// refused whatever the agent advertises.
		{name: "sse unsupported", servers: []McpServer{other("sse", "events")}, caps: withHTTP, want: "sse transport is not supported"},
		{name: "acp unsupported", servers: []McpServer{other("acp", "proxied")}, caps: withHTTP, want: "acp transport is not supported"},
	}
	for _, tc := range invalid {
		t.Run(tc.name, func(t *testing.T) {
			err := ValidateMCPServers(tc.servers, tc.caps)
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("error = %v, want substring %q", err, tc.want)
			}
			var rpc *RequestError
			if !errors.As(err, &rpc) || rpc.Code != CodeInvalidParams {
				t.Fatalf("error = %v, want invalid params", err)
			}
		})
	}
}
