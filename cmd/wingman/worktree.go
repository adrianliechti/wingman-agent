package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"text/tabwriter"
	"time"

	"github.com/adrianliechti/go-cli"
	"github.com/adrianliechti/wingman-agent/pkg/worktree"
)

const worktreeUsage = "Work in the Git worktree `NAME`, created on branch wingman/NAME if needed"

func worktreeCommand() *cli.Command {
	return &cli.Command{
		Name:        "worktree",
		Usage:       "Manage the Git worktrees Wingman created",
		Description: "Start a session in a worktree with 'wingman --worktree NAME'.",
		Commands: []*cli.Command{
			{
				Name:  "list",
				Usage: "List this repository's worktrees and agents' changes that were not applied",
				Action: func(ctx context.Context, cmd *cli.Command) error {
					wd, err := os.Getwd()
					if err != nil {
						return err
					}
					list, err := worktree.List(ctx, wd)
					if err != nil {
						return err
					}
					printWorktrees(cmd.Writer, list, time.Now())
					return nil
				},
			},
			{
				Name:        "remove",
				Usage:       "Delete a worktree, or an agent's changes that were not applied",
				ArgsUsage:   "NAME",
				Description: "Work that exists nowhere else is kept unless --force is given. The branch stays while it has commits of its own.",
				Flags:       []cli.Flag{cli.BoolFlag{Name: "force", Aliases: []string{"f"}, Usage: "Also lose uncommitted files and changes that were not applied"}},
				Action: func(ctx context.Context, cmd *cli.Command) error {
					if cmd.NArg() != 1 {
						return errors.New("worktree remove requires exactly one name (see 'wingman worktree list')")
					}
					wd, err := os.Getwd()
					if err != nil {
						return err
					}
					name := cmd.Args().First()
					if err := worktree.Remove(ctx, wd, name, cmd.Bool("force")); err != nil {
						return err
					}
					fmt.Fprintf(cmd.Writer, "Removed %s\n", name)
					return nil
				},
			},
		},
	}
}

func printWorktrees(out io.Writer, list []worktree.Worktree, now time.Time) {
	if len(list) == 0 {
		fmt.Fprintln(out, "No worktrees. Start a session in one with 'wingman --worktree NAME'.")
		return
	}
	table := tabwriter.NewWriter(out, 0, 4, 2, ' ', 0)
	fmt.Fprintln(table, "NAME\tAGE\tSTATE\tBRANCH\tPATH")
	for _, item := range list {
		state := "clean"
		switch {
		case item.Agent && item.InUse:
			state = "agent running"
		case item.Agent && item.Path == "":
			state = fmt.Sprintf("agent, %s not applied", files(item.Changes))
		case item.Agent:
			state = "agent, interrupted"
		case item.InUse:
			state = "in use"
		case item.Changes > 0:
			state = files(item.Changes) + " changed"
		}
		branch, path := item.Branch, item.Path
		if branch == "" {
			branch = "-"
		}
		if path == "" {
			path = "-"
		}
		fmt.Fprintf(table, "%s\t%s\t%s\t%s\t%s\n", item.Name, age(now.Sub(item.Created)), state, branch, path)
	}
	_ = table.Flush()
}

func files(count int) string {
	if count == 1 {
		return "1 file"
	}
	return fmt.Sprintf("%d files", count)
}

func age(d time.Duration) string {
	switch {
	case d < time.Minute:
		return "now"
	case d < time.Hour:
		return fmt.Sprintf("%dm", int(d.Minutes()))
	case d < 48*time.Hour:
		return fmt.Sprintf("%dh", int(d.Hours()))
	default:
		return fmt.Sprintf("%dd", int(d.Hours()/24))
	}
}

// enterWorktree returns the directory to work in and what to do at the end.
// Without a name both are trivial. leave reports on errOut where the work is;
// sessionID may be empty.
func enterWorktree(ctx context.Context, wd, name string, errOut io.Writer) (dir string, leave func(sessionID string), err error) {
	if name == "" {
		return wd, func(string) {}, nil
	}
	session, err := worktree.OpenSession(ctx, wd, name)
	if err != nil {
		return "", nil, err
	}
	if session.New {
		fmt.Fprintf(errOut, "Created worktree %s on branch %s\n", session.Dir, session.Branch)
		if count := session.SourceChanges(ctx); count > 0 {
			fmt.Fprintf(errOut, "It starts from the last commit, without your uncommitted changes to %s.\n", files(count))
		}
	}
	return session.Dir, func(sessionID string) {
		// The run may have been cancelled; the checkout still has to be settled.
		ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 30*time.Second)
		defer cancel()
		removed, err := session.Close(ctx)
		switch {
		case err != nil:
			fmt.Fprintf(errOut, "warning: worktree %s: %v\n", session.Dir, err)
		case removed:
			fmt.Fprintf(errOut, "Removed worktree %s, which held no changes\n", name)
		default:
			fmt.Fprintf(errOut, "Your work is in worktree %s\n", session.Dir)
			resume := ""
			if sessionID != "" {
				resume = " --resume " + sessionID
			}
			fmt.Fprintf(errOut, "  continue: wingman --worktree %s%s\n  delete:   wingman worktree remove %s\n", name, resume, name)
		}
	}, nil
}
