// Package agy bridges Antigravity's ACP v1 server, `agy acp`, to ACP v2.
package agy

import (
	"io"

	"github.com/adrianliechti/wingman-agent/pkg/acp"
	"github.com/adrianliechti/wingman-agent/pkg/acp/v1"
)

type Options struct {
	Path string
	// Args are passed to Path and name the acp subcommand: `acp` by default.
	Args []string
	Env  []string

	Stderr io.Writer
}

func New(opts Options) *v1.Agent {
	if opts.Path == "" {
		opts.Path = "agy"
	}
	if len(opts.Args) == 0 {
		opts.Args = []string{"acp"}
	}
	return v1.New(v1.Options{
		Name: "antigravity", Path: opts.Path, Args: opts.Args, Env: opts.Env, Stderr: opts.Stderr,
		Offer: &acp.InitializeResponse{
			Info: acp.Implementation{
				Name:    "antigravity-acp",
				Title:   new("Antigravity (ACP)"),
				Version: "0.1.0",
			},
			Capabilities: &acp.AgentCapabilities{
				Session: &acp.SessionCapabilities{
					Prompt: &acp.PromptCapabilities{
						Image:           &acp.Capability{},
						Audio:           &acp.Capability{},
						EmbeddedContext: &acp.Capability{},
					},
					Mcp:                   &acp.McpCapabilities{Stdio: &acp.Capability{}, Http: &acp.Capability{}},
					AdditionalDirectories: &acp.Capability{},
					Fork:                  &acp.Capability{},
				},
			},
		},
	})
}
