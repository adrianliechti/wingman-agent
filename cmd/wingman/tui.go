package main

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"os"
	"time"

	"github.com/adrianliechti/go-cli"
	"github.com/adrianliechti/wingman-agent/pkg/code"
	"github.com/adrianliechti/wingman-agent/pkg/code/remote"
	codetui "github.com/adrianliechti/wingman-agent/pkg/tui/code"
	"github.com/adrianliechti/wingman-agent/pkg/tui/theme"
)

type tuiOptions struct {
	Agent     string
	SessionID string
	Fork      bool
	Worktree  string
}

func tuiOptionsFrom(cmd *cli.Command) (tuiOptions, error) {
	opts := tuiOptions{
		Agent:     cmd.String("agent"),
		SessionID: cmd.String("resume"),
		Fork:      cmd.Bool("fork"),
		Worktree:  cmd.String("worktree"),
	}
	if cmd.Bool("continue") && opts.SessionID == "" {
		opts.SessionID = "latest"
	}
	if opts.Fork && opts.SessionID == "" {
		return tuiOptions{}, errors.New("--fork requires --continue or --resume")
	}
	return opts, nil
}

func latestSessionID(sessions []code.SessionInfo) string {
	id := ""
	var updated time.Time
	for _, s := range sessions {
		if id == "" || s.UpdatedAt.After(updated) {
			id = s.ID
			updated = s.UpdatedAt
		}
	}
	return id
}

func runTUI(ctx context.Context, opts tuiOptions) (err error) {
	theme.Auto()

	if _, ok := parseRemoteName(opts.Agent); ok && opts.Worktree != "" {
		return errors.New("--worktree is for this device; use --agent NAME@DEVICE:FOLDER")
	}
	wd, err := os.Getwd()
	if err != nil {
		return err
	}

	var first string // the session a worktree is continued with
	wd, leave, err := enterWorktree(ctx, wd, opts.Worktree, os.Stderr)
	if err != nil {
		return err
	}
	defer func() { leave(cmp.Or(first, opts.SessionID)) }()

	current, err := openAgentSession(ctx, wd, opts)
	for err == nil && current != nil {
		next := make(chan *agentSession, 1)
		restart := make(chan string, 1)
		first = cmp.Or(first, current.sessionID)
		app := codetui.New(ctx, current.host.agent, current.sessionID)
		app.WithDevices(deviceSource())
		app.WithAgents(codetui.AgentSource{
			List: listAgents,
			Open: func(wait context.Context, choice codetui.AgentChoice) error {
				name := choice.ID
				if agent, ok := current.host.agent.(*remote.Agent); ok {
					// Another agent of the same computer goes on in the same folder.
					if computer, folder := agent.Location(); computer == choice.Computer {
						name += ":" + folder
					}
				}
				opened, err := openAgentSession(ctx, wd, tuiOptions{Agent: name})
				if err != nil {
					return err
				}
				if wait.Err() != nil {
					return errors.Join(wait.Err(), opened.host.Close())
				}
				next <- opened
				return nil
			},
			Restart: func(sessionID string) { restart <- sessionID },
		})
		err = errors.Join(app.Run(), current.host.Close())
		select {
		case current = <-next:
		case sessionID := <-restart:
			var failed error
			current, failed = openAgentSession(ctx, wd, tuiOptions{SessionID: sessionID})
			err = errors.Join(err, failed)
		default:
			current = nil
		}
	}
	return err
}

type agentSession struct {
	host      *agentHost
	sessionID string
}

func openAgentSession(ctx context.Context, wd string, opts tuiOptions) (_ *agentSession, err error) {
	host, err := newAgentHost(ctx, wd, opts.Agent, opts.SessionID, true)
	if err != nil {
		return nil, err
	}
	defer func() {
		if err != nil {
			err = errors.Join(err, host.Close())
		}
	}()
	sessionID := opts.SessionID
	if sessionID == "latest" {
		sessions, err := host.agent.ListSessions(ctx)
		if err != nil {
			return nil, err
		}
		sessionID = latestSessionID(sessions)
	}
	switch {
	case sessionID != "" && opts.Fork:
		forker, ok := host.agent.(code.SessionForker)
		if !ok {
			return nil, fmt.Errorf("agent %q cannot fork sessions", opts.Agent)
		}
		sessionID, err = forker.ForkSession(ctx, sessionID, "")
	case sessionID != "":
		err = host.agent.LoadSession(ctx, sessionID)
	default:
		sessionID, err = host.agent.NewSession(ctx)
	}
	return &agentSession{host, sessionID}, err
}
