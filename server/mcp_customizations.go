package server

import (
	"encoding/json"
	"errors"
	"reflect"
	"time"

	"github.com/adrianliechti/wingman-agent/pkg/code"
	"github.com/adrianliechti/wingman-agent/pkg/mcp"
	"github.com/adrianliechti/wingman-agent/server/ahp"
	types "github.com/microsoft/agent-host-protocol/clients/go/ahptypes"
	"golang.org/x/oauth2"
)

const mcpCustomizationPrefix = "mcp:"

// mcpCustomizations describes the workspace's MCP servers to the sessions
// that use them. Each call builds new values: reducers change them in place.
func (p *Project) mcpCustomizations(provider string) []types.Customization {
	// Other agents bring their own servers, which the host does not see.
	if p.workspace == nil || provider != code.BuiltinAgentName {
		return nil
	}
	var result []types.Customization
	for _, server := range p.workspace.MCPServers() {
		customization := &types.McpServerCustomization{
			Type:  types.CustomizationTypeMcpServer,
			Id:    mcpCustomizationPrefix + server.Name,
			Uri:   p.fileURI(server.Path),
			Name:  server.Name,
			State: mcpServerState(server),
		}
		// The first entry is the effective decision.
		if enabled := server.Enablement.Workspace; enabled != nil {
			customization.Enablement = append(customization.Enablement, types.CustomizationEnablement{Value: &types.CustomizationEnablementWorkspace{Kind: string(types.CustomizationEnablementKindWorkspace), URI: p.directoryURI(), Enabled: *enabled}})
		}
		if enabled := server.Enablement.Global; enabled != nil {
			customization.Enablement = append(customization.Enablement, types.CustomizationEnablement{Value: &types.CustomizationEnablementGlobal{Kind: string(types.CustomizationEnablementKindGlobal), Enabled: *enabled}})
		}
		result = append(result, types.Customization{Value: customization})
	}
	return result
}

func mcpServerState(server code.MCPServer) types.McpServerState {
	failed := func(kind string) types.McpServerState {
		return types.McpServerState{Value: &types.McpServerErrorState{Kind: types.McpServerStatusError, Error: types.ErrorInfo{ErrorType: kind, Message: server.Error}}}
	}
	switch server.State {
	case mcp.StateConnected:
		return types.McpServerState{Value: &types.McpServerReadyState{Kind: types.McpServerStatusReady}}
	case mcp.StateDisabled, mcp.StateStopped:
		return types.McpServerState{Value: &types.McpServerStoppedState{Kind: types.McpServerStatusStopped}}
	case mcp.StateFailed, mcp.StateDisconnected:
		return failed("mcp_" + string(server.State))
	case mcp.StateUnapproved:
		return failed("mcp_approval_required")
	case mcp.StateLoginRequired:
		requirement := server.Login
		if requirement == nil {
			return failed("mcp_login_required")
		}
		state := &types.McpServerAuthRequiredState{
			Kind:   types.McpServerStatusAuthRequired,
			Reason: types.McpAuthRequiredReasonRequired,
			Resource: types.ProtectedResourceMetadata{
				Resource:             requirement.Resource.Resource,
				AuthorizationServers: requirement.Resource.AuthorizationServers,
				ScopesSupported:      requirement.Resource.ScopesSupported,
			},
			RequiredScopes: requirement.Scopes,
		}
		if requirement.Resource.ResourceName != "" {
			state.Resource.ResourceName = &requirement.Resource.ResourceName
		}
		if requirement.Expired {
			state.Reason = types.McpAuthRequiredReasonExpired
		}
		if requirement.ClientID != "" {
			state.OauthClient = &types.McpOAuthClient{ClientId: requirement.ClientID}
		}
		return types.McpServerState{Value: state}
	default:
		return types.McpServerState{Value: &types.McpServerStartingState{Kind: types.McpServerStatusStarting}}
	}
}

// mcpChanged tells web windows and the project's sessions of a server's change.
func (p *Project) mcpChanged() {
	p.workspaceChanged(Frame{Type: EvtMCPChanged})
	h := p.host
	h.mu.Lock()
	defer h.mu.Unlock()
	for _, a := range h.sessions {
		if a.project == p {
			a.syncCustomizations()
		}
	}
}

// syncCustomizations publishes what changed. Caller holds host.mu.
func (a *Session) syncCustomizations() {
	next := a.project.mcpCustomizations(a.state.Provider)
	if len(next) == 0 && len(a.state.Customizations) == 0 || reflect.DeepEqual(a.state.Customizations, next) {
		return
	}
	// A server's state changes often, and has an action of its own.
	var states []types.StateAction
	same := len(next) == len(a.state.Customizations)
	for i := 0; same && i < len(next); i++ {
		old, ok := a.state.Customizations[i].Value.(*types.McpServerCustomization)
		if !ok {
			same = false
			break
		}
		server := *next[i].Value.(*types.McpServerCustomization)
		if !reflect.DeepEqual(old.State, server.State) {
			states = append(states, types.StateAction{Value: &types.SessionMcpServerStateChangedAction{Type: types.ActionTypeSessionMcpServerStateChanged, Id: server.Id, State: server.State}})
		}
		server.State = old.State
		same = reflect.DeepEqual(*old, server)
	}
	if !same {
		states = []types.StateAction{{Value: &types.SessionCustomizationsChangedAction{Type: types.ActionTypeSessionCustomizationsChanged, Customizations: next}}}
	}
	for _, action := range states {
		a.sessionAction(action)
	}
}

// mcpServer resolves a customization's ID to the server's name. Caller holds host.mu.
func (a *Session) mcpServer(id string) (string, error) {
	for _, customization := range a.state.Customizations {
		if server, ok := customization.Value.(*types.McpServerCustomization); ok && server.Id == id {
			return server.Name, nil
		}
	}
	return "", ahp.InvalidParams("unknown customization: " + id)
}

// mcpAction applies a client's action on an MCP server. Caller holds host.mu;
// the returned function runs without it.
func (a *Session) mcpAction(action types.StateAction) (func() error, error) {
	p := a.project
	acknowledge := func() {
		p.host.mu.Lock()
		defer p.host.mu.Unlock()
		a.sessionAction(action)
		a.syncCustomizations()
	}
	switch v := action.Value.(type) {
	case *types.SessionMcpServerStartRequestedAction:
		name, err := a.mcpServer(v.Id)
		if err != nil {
			return nil, err
		}
		return func() error {
			if err := p.workspace.RestartMCPServer(name); err != nil {
				return err
			}
			acknowledge()
			p.connectMCP(nil)
			return nil
		}, nil
	case *types.SessionMcpServerStopRequestedAction:
		name, err := a.mcpServer(v.Id)
		if err != nil {
			return nil, err
		}
		return func() error {
			if err := p.workspace.StopMCPServer(name); err != nil {
				return err
			}
			acknowledge()
			return nil
		}, nil
	case *types.SessionCustomizationToggledAction:
		name, err := a.mcpServer(v.Id)
		if err != nil {
			return nil, err
		}
		var enablement code.MCPEnablement
		for _, decision := range v.Enablement {
			switch d := decision.Value.(type) {
			case *types.CustomizationEnablementGlobal:
				enablement.Global = &d.Enabled
			case *types.CustomizationEnablementWorkspace:
				if d.URI != p.directoryURI() {
					return nil, ahp.InvalidParams("unknown workspace: " + d.URI)
				}
				enablement.Workspace = &d.Enabled
			default:
				return nil, ahp.InvalidParams("MCP servers are enabled globally or for a workspace; its sessions share them")
			}
		}
		return func() error {
			if err := p.setMCPEnablement(name, enablement); err != nil {
				return err
			}
			acknowledge()
			return nil
		}, nil
	}
	return nil, ahp.InvalidParams("unsupported action")
}

func (p *Project) setMCPEnablement(name string, enablement code.MCPEnablement) error {
	mcpConfigMu.Lock()
	defer mcpConfigMu.Unlock()
	global := false
	for _, server := range p.workspace.MCPServers() {
		if server.Name == name {
			global = !reflect.DeepEqual(server.Enablement.Global, enablement.Global)
		}
	}
	if err := p.workspace.SetMCPEnablement(name, enablement); err != nil {
		return err
	}
	p.connectMCP(nil)
	if global {
		p.reloadOtherMCP()
	}
	return nil
}

// authenticate gives an MCP server the token a client obtained for it.
func (h *Host) authenticate(raw json.RawMessage) (any, error) {
	var params types.AuthenticateParams
	if json.Unmarshal(raw, &params) != nil || params.Channel != types.RootResourceURI || params.Resource == "" || params.Token == "" {
		return nil, ahp.InvalidParams("root channel, resource and token required")
	}
	projects, only := h.loaded(), ""
	if params.Target != nil {
		target, ok := params.Target.Value.(*types.McpServerAuthenticateTarget)
		if !ok {
			return nil, ahp.InvalidParams("unsupported authentication target")
		}
		a, ch, err := h.ensureSession(target.Session)
		if err != nil {
			return nil, err
		}
		if ch != nil {
			return nil, ahp.InvalidParams("session channel required")
		}
		h.mu.Lock()
		only, err = a.mcpServer(target.CustomizationId)
		h.mu.Unlock()
		if err != nil {
			return nil, err
		}
		projects = []*Project{a.project}
	}
	token := &oauth2.Token{AccessToken: params.Token, TokenType: "Bearer"}
	if params.ExpiresIn != nil {
		token.Expiry = time.Now().Add(time.Duration(*params.ExpiresIn) * time.Second)
	}
	found := false
	for _, p := range projects {
		if p.workspace == nil || !p.beginOperation() {
			continue
		}
		matched := false
		for _, server := range p.workspace.MCPServers() {
			if only != "" && server.Name != only {
				continue
			}
			// A token only goes to the resource it was issued for.
			if server.Login != nil && server.Login.Resource.Resource == params.Resource {
				p.workspace.MCP.SetToken(server.Name, token)
				matched = true
			}
		}
		if matched {
			found = true
			p.connectMCP(nil)
		}
		p.operations.Done()
	}
	if !found {
		return nil, errors.New("no MCP server waits for a login to " + params.Resource)
	}
	return types.AuthenticateResult{}, nil
}
