package main

import (
	"context"
	"fmt"
	"log/slog"
	"os"
	"strings"

	"github.com/adrianliechti/go-cli"
	"github.com/adrianliechti/wingman-agent/pkg/acp/agy"
	"github.com/adrianliechti/wingman-agent/pkg/acp/claude"
	"github.com/adrianliechti/wingman-agent/pkg/acp/codex"
	"github.com/adrianliechti/wingman-agent/pkg/acp/pi"
	"github.com/adrianliechti/wingman-agent/pkg/acp/server"
	agycli "github.com/adrianliechti/wingman-agent/pkg/external/agy"
	claudecli "github.com/adrianliechti/wingman-agent/pkg/external/claude"
	codexcli "github.com/adrianliechti/wingman-agent/pkg/external/codex"
	picli "github.com/adrianliechti/wingman-agent/pkg/external/pi"
)

type acpBackend string

const (
	acpBackendNative  acpBackend = "native"
	acpBackendWingman acpBackend = "wingman"
)

func parseACPBackend(value string) (acpBackend, error) {
	switch acpBackend(strings.ToLower(strings.TrimSpace(value))) {
	case acpBackendNative:
		return acpBackendNative, nil
	case acpBackendWingman:
		return acpBackendWingman, nil
	default:
		return "", fmt.Errorf("unknown ACP backend %q (choose native or wingman)", value)
	}
}

func acpCommand() *cli.Command {
	listen := cli.StringFlag{Name: "listen", ActionOnly: true, Usage: "Serve ACP over TCP at `ADDRESS` instead of using stdin and stdout"}
	model := cli.StringFlag{Name: "model", Value: "default", Usage: "Use model `ID` for new sessions"}
	effort := cli.StringFlag{Name: "effort", Usage: "Set the reasoning effort `LEVEL` for the selected model"}
	return &cli.Command{
		Name:         "acp",
		Usage:        "Run an Agent Client Protocol server",
		Description:  "The default server is wingman. External agents use their own configuration and login by default. Choose --backend wingman to send model requests through WINGMAN_URL (default http://localhost:4242).",
		Flags:        []cli.Flag{listen},
		ValidateArgs: cli.ExactArgs(0),
		Action:       runACP,
		Commands: []*cli.Command{
			{
				Name:         "wingman",
				Usage:        "Serve the built-in agent",
				Flags:        []cli.Flag{listen},
				ValidateArgs: cli.ExactArgs(0),
				Action:       runACP,
			},
			acpTarget("antigravity", runACPAgy),
			acpTarget("claude", runACPClaude, model, effort),
			acpTarget("codex", runACPCodex, model, effort),
			acpTarget("pi", runACPPi),
		},
	}
}

func runACP(ctx context.Context, cmd *cli.Command) error {
	slog.SetDefault(slog.New(slog.NewTextHandler(cmd.ErrWriter, nil)))
	if listen := cmd.String("listen"); listen != "" {
		return server.ListenAndServe(ctx, listen)
	}
	return server.Run(ctx, cmd.Reader, cmd.Writer)
}

func acpTarget(name string, run func(context.Context, *cli.Command, acpBackend) error, flags ...cli.Flag) *cli.Command {
	return &cli.Command{
		Name: name,
		Flags: append(flags,
			cli.StringFlag{Name: "backend", Value: string(acpBackendNative), Usage: "Choose the model backend `NAME` (native or wingman)"},
			cli.BoolFlag{Name: "debug", Usage: "Log JSON-RPC traffic to stderr"},
		),
		ValidateArgs: cli.ExactArgs(0),
		Action: func(ctx context.Context, cmd *cli.Command) error {
			backend, err := parseACPBackend(cmd.String("backend"))
			if err != nil {
				return err
			}
			slog.SetDefault(slog.New(slog.NewTextHandler(cmd.ErrWriter, nil)))
			return run(ctx, cmd, backend)
		},
	}
}

func runACPAgy(ctx context.Context, cmd *cli.Command, backend acpBackend) error {
	opts := agy.Options{
		Path: agycli.BinPath(),
		Env:  os.Environ(),
	}
	if backend == acpBackendWingman {
		cfg, err := agycli.NewConfig(ctx, nil)
		if err != nil {
			return err
		}
		dir, err := agycli.ConfigDir()
		if err != nil {
			return err
		}
		if err := agycli.WriteSettings(dir); err != nil {
			return err
		}
		opts.Env = agycli.BuildEnv(os.Environ(), cfg)
		opts.Args = agycli.BuildArgs(dir, cfg, []string{"acp"})
	}

	return agy.Run(ctx, opts, cmd.Reader, cmd.Writer, acpLogger(cmd))
}

func runACPClaude(ctx context.Context, cmd *cli.Command, backend acpBackend) error {
	cwd, err := os.Getwd()
	if err != nil {
		return err
	}

	opts := claude.Options{
		Model:  cmd.String("model"),
		Effort: cmd.String("effort"),
		Cwd:    cwd,
		Env:    os.Environ(),
	}
	if backend == acpBackendWingman {
		cfg, err := claudecli.NewConfig(ctx, nil)
		if err != nil {
			return err
		}
		opts.Env = claudecli.BuildEnv(os.Environ(), cfg)
		opts.ExternalAuth = true
		opts.Args = claudecli.BuildArgs(cfg)
	}

	return claude.Run(ctx, opts, cmd.Reader, cmd.Writer, acpLogger(cmd))
}

func runACPCodex(ctx context.Context, cmd *cli.Command, backend acpBackend) error {
	opts := codex.Options{
		Model:  cmd.String("model"),
		Effort: cmd.String("effort"),
		Env:    os.Environ(),
	}
	if backend == acpBackendWingman {
		cfg, err := codexcli.NewConfig(ctx, nil)
		if err != nil {
			return err
		}
		cleanup, err := codexcli.PrepareModelCatalog(cfg)
		if err != nil {
			return err
		}
		defer cleanup()
		opts.Env = codexcli.BuildEnv(os.Environ(), cfg)
		opts.ExtraArgs = codexcli.BuildArgs(cfg)
		endpoint := strings.TrimSpace(os.Getenv("OTEL_EXPORTER_OTLP_ENDPOINT"))
		if endpoint = strings.TrimRight(endpoint, "/"); endpoint != "" {
			opts.ExtraArgs = append(opts.ExtraArgs, codexOTLPArgs(endpoint)...)
		}
	}

	return codex.Run(ctx, opts, cmd.Reader, cmd.Writer, acpLogger(cmd))
}

func codexOTLPArgs(endpoint string) []string {
	exporter := func(path string) string {
		return fmt.Sprintf(`{ otlp-http = { endpoint = %q, protocol = "json" } }`, endpoint+path)
	}
	return []string{
		"--config", "analytics.enabled=true",
		"--config", "otel.exporter=" + exporter("/v1/logs"),
		"--config", "otel.metrics_exporter=" + exporter("/v1/metrics"),
	}
}

func runACPPi(ctx context.Context, cmd *cli.Command, backend acpBackend) error {
	opts := pi.Options{
		Path:        picli.BinPath(),
		Env:         os.Environ(),
		SessionsDir: picli.NativeSessionsDir(),
	}
	if backend == acpBackendWingman {
		cfg, err := picli.NewConfig(ctx, nil)
		if err != nil {
			return err
		}
		dir, err := picli.ConfigDir()
		if err != nil {
			return err
		}
		if err := picli.WriteModels(dir, cfg); err != nil {
			return err
		}
		opts.Env = picli.BuildEnv(os.Environ(), dir)
		opts.Args = picli.BuildArgs(cfg)
		opts.SessionsDir = picli.SessionsDir(dir)
	}

	return pi.Run(ctx, opts, cmd.Reader, cmd.Writer, acpLogger(cmd))
}

func acpLogger(cmd *cli.Command) *slog.Logger {
	level := slog.LevelWarn
	if cmd.Bool("debug") {
		level = slog.LevelDebug
	}
	return slog.New(slog.NewTextHandler(cmd.ErrWriter, &slog.HandlerOptions{Level: level}))
}
