package acp

import (
	"context"
	"time"
)

// _session/steering is a pre-standard extension. Wingman's agent advertises
// it under a namespaced key so its initialize response conforms to ACP v2.
const (
	MethodSessionSteering = "_session/steering"
	SteeringMetaKey       = "com.adrianliechti.wingman-agent/steering"
)

type SteeringResponse struct {
	Outcome string `json:"outcome"`
	Reason  string `json:"reason,omitempty"`
}

// SessionSteerer inserts input into an existing turn. Only a definite
// rejection (false, nil) permits the caller to submit a fresh prompt.
type SessionSteerer interface {
	SteerSession(context.Context, PromptRequest) (bool, error)
}

func (c *AgentConnection) steer(ctx context.Context, agent SessionSteerer, p PromptRequest) (SteeringResponse, error) {
	for _, key := range []string{SteeringMetaKey, "steering"} {
		settings, _ := p.Meta[key].(Meta)
		if behavior, ok := settings["idleBehavior"]; ok && behavior != "promptRequired" {
			return SteeringResponse{}, NewInvalidParams("unsupported steering idleBehavior")
		}
	}

	// A late correction stays with the host. It may already have other
	// follow-ups queued, and only session/prompt owns a new turn's lifecycle.
	idle := SteeringResponse{Outcome: "promptRequired", Reason: "noRunningTurn"}
	c.mu.Lock()
	s := c.sessions[p.SessionId]
	if !c.activeLocked(p.SessionId, s) {
		c.mu.Unlock()
		return SteeringResponse{}, SessionNotFound(p.SessionId)
	}
	t := s.turn
	if t == nil || t.accept == nil || Arrival(ctx) < t.sequence {
		c.mu.Unlock()
		return idle, nil
	}
	select {
	case <-t.accepted:
	default:
		c.mu.Unlock()
		return idle, nil
	}
	// Reserve a place in wire order, then let requests for other sessions
	// proceed while this turn's previous correction is in flight.
	previous, done := t.lastSteer, make(chan struct{})
	t.lastSteer = done
	c.mu.Unlock()
	registerPrompt(ctx)
	if previous != nil {
		select {
		case <-previous:
		case <-ctx.Done():
			// Answer the cancellation now, preserving the order of the
			// requests on either side of it.
			go func() { <-previous; close(done) }()
			return SteeringResponse{}, ctx.Err()
		}
	}
	defer close(done)
	if err := ctx.Err(); err != nil {
		return SteeringResponse{}, err
	}
	if t.ctx.Err() != nil {
		return idle, nil
	}
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	stop := context.AfterFunc(t.ctx, cancel)
	defer func() { stop(); cancel() }()
	ok, err := agent.SteerSession(ctx, p)
	if err != nil {
		return SteeringResponse{}, err
	}
	if !ok {
		return idle, nil
	}
	return SteeringResponse{Outcome: "injected"}, nil
}
