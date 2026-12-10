package mcp

import (
	"context"
	"errors"
	"fmt"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// CallTool runs a tool on the named server; a call is never repeated once the server may have received it.
func (m *Manager) CallTool(ctx context.Context, server string, params *mcp.CallToolParams) (*mcp.CallToolResult, error) {
	var result *mcp.CallToolResult
	err := m.do(ctx, server, func(session *mcp.ClientSession) error {
		var err error
		result, err = session.CallTool(ctx, params)
		return err
	})
	return result, err
}

func (m *Manager) ListTools(ctx context.Context, server string) ([]*mcp.Tool, error) {
	var tools []*mcp.Tool
	err := m.do(ctx, server, func(session *mcp.ClientSession) error {
		return retry(ctx, func() error {
			tools = nil
			for tool, err := range session.Tools(ctx, nil) {
				if err != nil {
					return err
				}
				if tool != nil {
					tools = append(tools, tool)
				}
			}
			return nil
		})
	})
	return tools, err
}

// do connects at most once for op: when the session has ended, or when the server no longer knows it.
func (m *Manager) do(ctx context.Context, name string, op func(*mcp.ClientSession) error) error {
	session, reconnected, err := m.liveSession(ctx, name)
	if err != nil {
		return err
	}
	err = op(session)
	if reconnected || !errors.Is(err, mcp.ErrSessionMissing) {
		return err
	}
	if m.drop(name, session) {
		_ = session.Close()
	}
	if session, _, err = m.liveSession(ctx, name); err != nil {
		return err
	}
	return op(session)
}

func (m *Manager) liveSession(ctx context.Context, name string) (*mcp.ClientSession, bool, error) {
	m.mu.RLock()
	session, lost := m.sessions[name], m.lost[name]
	m.mu.RUnlock()
	if session != nil {
		return session, false, nil
	}
	server, ok := m.Servers[name]
	if !lost || !ok {
		return nil, false, fmt.Errorf("MCP server %q is not connected", name)
	}
	if err := m.connect(ctx, name, server); err != nil {
		return nil, false, err
	}
	if session = m.Session(name); session == nil {
		return nil, false, fmt.Errorf("MCP server %q is not connected", name)
	}
	return session, true, nil
}
