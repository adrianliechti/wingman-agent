package server

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"time"

	"github.com/adrianliechti/wingman-agent/pkg/code"
	types "github.com/microsoft/agent-host-protocol/clients/go/ahptypes"
)

const (
	errorTypeLogin = "auth_required"
	// loginMeta lists the logins the web client offers next to the error. AHP
	// itself only knows logins whose token the client obtains.
	loginMeta = "wingman.login"
)

func (c *sessionController) setLoginError(err *code.LoginError) {
	c.mu.Lock()
	c.loginError = err
	c.mu.Unlock()
}

// errorInfo describes a failed turn to clients. Caller holds c.mu.
func (c *sessionController) errorInfo(message string) types.ErrorInfo {
	info := types.ErrorInfo{ErrorType: "agent", Message: message}
	// A later failure has another message, and needs no login.
	if c.loginError != nil && c.loginError.Message == message {
		info.ErrorType = errorTypeLogin
		if len(c.loginError.Methods) > 0 {
			methods, _ := json.Marshal(c.loginError.Methods)
			info.Meta = map[string]json.RawMessage{loginMeta: methods}
		}
	}
	return info
}

// missingLogin tells the web client which logins to offer before a turn.
func (s *Server) missingLogin(w http.ResponseWriter, r *http.Request) {
	ctx, cancel := context.WithTimeout(r.Context(), 10*time.Second)
	defer cancel()
	methods := []code.LoginMethod{}
	if b := s.Project.startedBackend(r.URL.Query().Get("agent")); b != nil {
		if agent, ok := b.agent.(code.LoginAgent); ok {
			missing, err := agent.MissingLogin(ctx)
			if err != nil {
				http.Error(w, err.Error(), http.StatusBadGateway)
				return
			}
			methods = append(methods, missing...)
		}
	}
	writeJSON(w, methods)
}

// loginAgent runs an agent's own login on this computer. It ends with the
// request, so a client that goes away gives the login up.
func (s *Server) loginAgent(ctx context.Context, request struct {
	Agent  string `json:"agent"`
	Method string `json:"method"`
}) (any, error) {
	p := s.Project
	if !p.beginOperation() {
		return nil, errors.New("the workspace is closing")
	}
	defer p.operations.Done()
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	defer context.AfterFunc(p.ctx, cancel)()

	b := p.startedBackend(request.Agent)
	if b == nil {
		return nil, fmt.Errorf("agent %q is not running", request.Agent)
	}
	agent, ok := b.agent.(code.LoginAgent)
	if !ok {
		return nil, fmt.Errorf("agent %q has no login", request.Agent)
	}
	if err := agent.Login(ctx, request.Method); err != nil {
		return nil, err
	}
	return struct{}{}, nil
}
