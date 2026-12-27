package acp

import (
	"fmt"
	"net/url"
	"path/filepath"
	"strings"

	"golang.org/x/net/http/httpguts"
)

// ValidateMCPServers checks the transport union and the fields needed to hand
// an ACP-provided server to an underlying agent. All Wingman bridges
// support stdio and opt into additional transports explicitly.
func ValidateMCPServers(servers []McpServer, capabilities McpCapabilities) error {
	if err := validateMCPServers(servers, capabilities); err != nil {
		return NewInvalidParams(err.Error())
	}
	return nil
}

func validateMCPServers(servers []McpServer, capabilities McpCapabilities) error {
	seen := make(map[string]bool, len(servers))
	for i, server := range servers {
		name := ""
		switch {
		case server.Stdio != nil && server.Http == nil:
			name = strings.TrimSpace(server.Stdio.Name)
			if strings.TrimSpace(server.Stdio.Command) == "" {
				return fmt.Errorf("MCP server %d (%s): stdio command is required", i+1, name)
			}
			if !filepath.IsAbs(server.Stdio.Command) || strings.ContainsRune(server.Stdio.Command, '\x00') {
				return fmt.Errorf("MCP server %d (%s): stdio command must be an absolute path", i+1, name)
			}
			for _, arg := range server.Stdio.Args {
				if strings.ContainsRune(arg, '\x00') {
					return fmt.Errorf("MCP server %d (%s): invalid command argument", i+1, name)
				}
			}
			if err := validateEnvironment(server.Stdio.Env); err != nil {
				return fmt.Errorf("MCP server %d (%s): %w", i+1, name, err)
			}
		case server.Http != nil && server.Stdio == nil:
			name = strings.TrimSpace(server.Http.Name)
			if capabilities.Http == nil {
				return fmt.Errorf("MCP server %d (%s): HTTP transport is not supported", i+1, name)
			}
			if strings.TrimSpace(server.Http.Url) == "" {
				return fmt.Errorf("MCP server %d (%s): HTTP URL is required", i+1, name)
			}
			u, err := url.Parse(server.Http.Url)
			if err != nil || u.Hostname() == "" || (u.Scheme != "http" && u.Scheme != "https") {
				return fmt.Errorf("MCP server %d (%s): expected an HTTP or HTTPS URL", i+1, name)
			}
			if err := validateHeaders(server.Http.Headers); err != nil {
				return fmt.Errorf("MCP server %d (%s): %w", i+1, name, err)
			}
		case server.Stdio == nil && server.Http == nil && len(server.Other) > 0:
			return fmt.Errorf("MCP server %d: %s transport is not supported", i+1, server.Type())
		default:
			return fmt.Errorf("MCP server %d must specify exactly one transport", i+1)
		}
		if name == "" {
			return fmt.Errorf("MCP server %d has no name", i+1)
		}
		if seen[name] {
			return fmt.Errorf("duplicate MCP server name %q", name)
		}
		seen[name] = true
	}
	return nil
}

func validateEnvironment(variables []EnvVariable) error {
	seen := make(map[string]bool, len(variables))
	for _, variable := range variables {
		name := strings.TrimSpace(variable.Name)
		if name == "" {
			return fmt.Errorf("environment variable name is required")
		}
		if strings.ContainsAny(variable.Name, "=\x00") || strings.ContainsRune(variable.Value, '\x00') {
			return fmt.Errorf("invalid environment variable")
		}
		if seen[name] {
			return fmt.Errorf("duplicate environment variable %q", name)
		}
		seen[name] = true
	}
	return nil
}

func validateHeaders(headers []HttpHeader) error {
	seen := make(map[string]bool, len(headers))
	for _, header := range headers {
		name := strings.TrimSpace(header.Name)
		if name == "" {
			return fmt.Errorf("HTTP header name is required")
		}
		if !httpguts.ValidHeaderFieldName(header.Name) || !httpguts.ValidHeaderFieldValue(header.Value) {
			return fmt.Errorf("invalid HTTP header")
		}
		key := strings.ToLower(name)
		if seen[key] {
			return fmt.Errorf("duplicate HTTP header %q", name)
		}
		seen[key] = true
	}
	return nil
}

// MCPUnavailable deliberately omits launch errors. They may contain command
// arguments or credentials embedded in a server's URL.
func MCPUnavailable(name string) SessionUpdate {
	return UpdateNotice(NoticeSeverityWarning, "MCP server unavailable", fmt.Sprintf("Could not connect to %q. This session will continue without its tools.", name))
}
