package acp

import (
	"fmt"
	"strings"
)

// ValidateMCPServers checks the transport union and the fields needed to hand
// an ACP-provided server to an underlying agent. Stdio is part of baseline ACP;
// optional transports must be advertised through capabilities.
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
		key := strings.ToLower(name)
		if seen[key] {
			return fmt.Errorf("duplicate HTTP header %q", name)
		}
		seen[key] = true
	}
	return nil
}
