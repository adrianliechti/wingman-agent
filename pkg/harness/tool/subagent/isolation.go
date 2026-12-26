package subagent

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/adrianliechti/wingman-agent/pkg/harness/tool"
)

const (
	isolationWorktree = "worktree"

	// ApplyToolName is the host's tool that brings in an isolated agent's
	// changes. It is for the agent that delegated the work, never for others.
	ApplyToolName = "agent_apply"
)

var errNoIsolation = errors.New("worktrees are not available in this session; omit isolation")

// Isolate opens the private checkout of an agent. The files are the shared
// ones as they are now, or the agent's own if it left unapplied changes.
type Isolate func(ctx context.Context, agentID string) (*Checkout, error)

// Checkout is a private copy of the workspace that lasts for one turn.
type Checkout struct {
	Dir string
	// Resumed says that the files are the agent's own from its last turn.
	Resumed bool
	// Tools is the catalog with the file and command tools bound to Dir.
	Tools func() []tool.Tool
	// Context replaces Options.SharedContext.
	Context func([]tool.Tool) string
	// Close stops what still runs in the checkout, keeps the changes and
	// describes them for the agent that delegated the work.
	Close func(context.Context) (report string, err error)
}

// enterCheckout makes sure that the turn has a checkout, and tells the agent
// when its files are not the ones it remembers.
func (r *subagentRunner) enterCheckout(ctx context.Context) (note string, err error) {
	if r.checkout != nil {
		return "", nil
	}
	if r.isolate == nil {
		return "", errNoIsolation
	}
	if r.checkout, err = r.isolate(ctx, r.spec.AgentID); err != nil {
		return "", fmt.Errorf("reopen the agent's worktree: %w", err)
	}
	if r.checkout.Resumed {
		return "[Your worktree is as you left it, without ignored files.]\n\n", nil
	}
	return "[Your worktree starts over from the current shared files. Changes you made earlier are in it only if they were applied. Read files again before you edit them.]\n\n", nil
}

func (r *subagentRunner) leaveCheckout(ctx context.Context) (string, error) {
	// The work is kept even when the turn was cancelled.
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 2*time.Minute)
	defer cancel()
	report, err := r.checkout.Close(ctx)
	r.checkout = nil
	if err != nil {
		return "", fmt.Errorf("close the agent's worktree: %w", err)
	}
	return report, nil
}
