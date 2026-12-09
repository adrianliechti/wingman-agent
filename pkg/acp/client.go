package acp

import (
	"context"
	"errors"
	"fmt"
	"io"
	"sync"
	"unicode/utf8"

	sdk "github.com/coder/acp-go-sdk"
	"github.com/google/uuid"
)

// SessionClient runs foreground ACP v2 turns. Each prompt is acknowledged on
// insertion and completes when the session reports idle. Call UpdateState for
// each state_update received by the notification handler.
type SessionClient struct {
	*sdk.Connection
	mu    sync.Mutex
	turns map[sdk.SessionId]chan turnResult
}

type turnResult struct {
	response sdk.PromptResponse
	err      error
}

func (c *SessionClient) Connect(handler sdk.MethodHandler, out io.Writer, in io.Reader) {
	c.turns = make(map[sdk.SessionId]chan turnResult)
	c.Connection = sdk.NewConnection(handler, out, in)
}

type SessionAgentInfo struct {
	ProtocolVersion int
	Info            *sdk.Implementation
	Capabilities    struct {
		Session *struct {
			Delete *struct{}
			Prompt struct{ Image, EmbeddedContext *struct{} }
		}
	}
}

func (c *SessionClient) Initialize(ctx context.Context, info *sdk.Implementation, capabilities map[string]any) (SessionAgentInfo, error) {
	params := map[string]any{"protocolVersion": 2, "info": info, "capabilities": capabilities}
	response, err := sdk.SendRequest[SessionAgentInfo](c.Connection, ctx, "initialize", params)
	if err != nil {
		return response, fmt.Errorf("ACP v2 initialization failed: %w", err)
	}
	if response.ProtocolVersion != 2 {
		return response, fmt.Errorf("executable requires ACP v2, agent selected version %d", response.ProtocolVersion)
	}
	if response.Capabilities.Session == nil {
		return response, errors.New("ACP v2 agent does not advertise sessions")
	}
	if response.Info == nil || response.Info.Name == "" || response.Info.Version == "" {
		return response, errors.New("invalid ACP v2 implementation information")
	}
	return response, nil
}

type StateUpdate struct {
	State      string
	StopReason sdk.StopReason
	Usage      *sdk.Usage
	Error      *sdk.RequestError
}

func (c *SessionClient) UpdateState(id sdk.SessionId, u StateUpdate) {
	if u.State != "idle" {
		return
	}
	result := turnResult{response: sdk.PromptResponse{StopReason: u.StopReason, Usage: u.Usage}}
	if u.StopReason == "error" {
		if u.Error != nil {
			result.err = u.Error
		} else {
			result.err = errors.New("ACP agent reported a turn error")
		}
	}
	if result.response.StopReason == "" {
		result.response.StopReason = sdk.StopReasonEndTurn
	}
	c.mu.Lock()
	idle := c.turns[id]
	if idle != nil {
		select {
		case idle <- result:
		default:
		}
	}
	c.mu.Unlock()
}

func (c *SessionClient) Prompt(ctx context.Context, p sdk.PromptRequest, key string, accepted func(string)) (sdk.PromptResponse, error) {
	idle := make(chan turnResult, 1)
	c.mu.Lock()
	if c.turns[p.SessionId] != nil {
		c.mu.Unlock()
		return sdk.PromptResponse{}, errors.New("ACP prompt already pending")
	}
	c.turns[p.SessionId] = idle
	c.mu.Unlock()
	defer func() {
		c.mu.Lock()
		delete(c.turns, p.SessionId)
		c.mu.Unlock()
	}()
	if key == "" {
		key = uuid.NewString()
	} else if utf8.RuneCountInString(key) > 255 {
		key = uuid.NewSHA1(uuid.NameSpaceOID, []byte(key)).String()
	}
	ack, err := sdk.SendRequest[struct{ MessageId *string }](c.Connection, ctx, "session/prompt", map[string]any{"sessionId": p.SessionId, "prompt": p.Prompt, "idempotencyKey": key})
	if err != nil {
		return sdk.PromptResponse{}, err
	}
	if ack.MessageId == nil {
		return sdk.PromptResponse{}, errors.New("missing ACP v2 prompt messageId")
	}
	if accepted != nil {
		accepted(*ack.MessageId)
	}

	select {
	case result := <-idle:
		return result.response, result.err
	case <-ctx.Done():
		return sdk.PromptResponse{}, ctx.Err()
	case <-c.Done():
		select {
		case result := <-idle:
			return result.response, result.err
		default:
			return sdk.PromptResponse{}, io.ErrUnexpectedEOF
		}
	}
}
