package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"text/tabwriter"

	"github.com/adrianliechti/go-cli"
	"github.com/adrianliechti/wingman-agent/pkg/mcp"
)

const (
	mcpScopeGlobal  = "global"
	mcpScopeProject = "project"
)

type mcpEntry struct {
	Name   string
	Scope  string
	Path   string
	Server mcp.ServerConfig
}

func mcpCommand() *cli.Command {
	return &cli.Command{
		Name:        "mcp",
		Usage:       "Manage MCP servers",
		Description: "Project servers override global servers with the same name. Adding a remote server or logging in may open a browser for OAuth. Credentials are stored in ~/.wingman/mcp-credentials.json.",
		Commands: []*cli.Command{
			{Name: "list", Aliases: []string{"ls"}, Usage: "List configured servers", ValidateArgs: cli.ExactArgs(0), Action: runMCPList},
			{Name: "get", Usage: "Show a server's configuration", ArgsUsage: "NAME", ValidateArgs: cli.ExactArgs(1), Action: runMCPGet},
			mcpAddCommand(),
			{
				Name: "remove", Aliases: []string{"rm"},
				Usage: "Remove a server", ArgsUsage: "NAME",
				Flags:        []cli.Flag{cli.StringFlag{Name: "scope", Aliases: []string{"s"}, Usage: "Remove only from the specified `SCOPE` (global or project)"}},
				ValidateArgs: cli.ExactArgs(1),
				Action:       runMCPRemove,
			},
			{
				Name: "login", Usage: "Log in to a remote server with OAuth", ArgsUsage: "NAME",
				Flags:        []cli.Flag{cli.Option[portNumber]{Name: "callback-port", Usage: "Override the OAuth callback port with `N`"}},
				ValidateArgs: cli.ExactArgs(1),
				Action:       runMCPLogin,
			},
			{Name: "logout", Usage: "Forget stored OAuth credentials", ArgsUsage: "NAME", ValidateArgs: cli.ExactArgs(1), Action: runMCPLogout},
		},
	}
}

func mcpAddCommand() *cli.Command {
	return &cli.Command{
		Name:        "add",
		Usage:       "Add a remote or stdio MCP server",
		ArgsUsage:   "NAME (URL | -- COMMAND [ARG...])",
		Description: "Use a URL for a remote server or put the stdio command after --.\n\n  wingman mcp add remote https://mcp.example.com/mcp\n  wingman mcp add fs -- npx -y @modelcontextprotocol/server-filesystem .",
		Flags: []cli.Flag{
			cli.StringFlag{Name: "url", Usage: "Set the remote server `URL`"},
			cli.StringFlag{Name: "transport", Aliases: []string{"t"}, Usage: "Choose the transport `TYPE` (http, sse or stdio)"},
			cli.StringSliceFlag{Name: "header", Aliases: []string{"H"}, NoSplit: true, Usage: "Send the header `KEY: VALUE` to the remote server (repeatable)"},
			cli.StringMapFlag{Name: "env", Aliases: []string{"e"}, NoSplit: true, Usage: "Set `KEY=VALUE` for the stdio server (repeatable)"},
			cli.StringFlag{Name: "client-id", Usage: "Use a pre-registered OAuth client `ID`"},
			cli.Option[portNumber]{Name: "callback-port", Usage: "Use port `N` for the OAuth callback", DefaultText: strconv.Itoa(mcp.DefaultCallbackPort)},
			cli.StringFlag{Name: "scope", Aliases: []string{"s"}, Value: mcpScopeGlobal, Usage: "Choose the configuration `SCOPE` (global or project)"},
			cli.BoolFlag{Name: "no-login", Usage: "Skip connection and login after adding"},
		},
		ValidateArgs: cli.MinimumArgs(1),
		Action:       runMCPAdd,
	}
}

func mcpConfigPath(scope string) (string, error) {
	switch scope {
	case mcpScopeGlobal:
		path := mcp.GlobalConfigPath()

		if path == "" {
			return "", errors.New("cannot resolve the global mcp.json path")
		}

		return path, nil
	case mcpScopeProject:
		wd, err := os.Getwd()

		if err != nil {
			return "", err
		}

		return filepath.Join(wd, "mcp.json"), nil
	default:
		return "", fmt.Errorf("unknown scope %q (use global or project)", scope)
	}
}

// loadMCPEntries merges both configs the way the agent does: project
// definitions shadow global ones of the same name.
func loadMCPEntries() ([]mcpEntry, error) {
	byName := map[string]mcpEntry{}

	for _, scope := range []string{mcpScopeGlobal, mcpScopeProject} {
		path, err := mcpConfigPath(scope)

		if err != nil {
			return nil, err
		}

		cfg, err := mcp.LoadConfig(path)

		if errors.Is(err, os.ErrNotExist) {
			continue
		}

		if err != nil {
			return nil, fmt.Errorf("%s: %w", path, err)
		}

		for name, server := range cfg.Servers {
			byName[name] = mcpEntry{Name: name, Scope: scope, Path: path, Server: server}
		}
	}

	entries := make([]mcpEntry, 0, len(byName))

	for _, name := range slices.Sorted(maps.Keys(byName)) {
		entries = append(entries, byName[name])
	}

	return entries, nil
}

func findMCPEntry(name string) (mcpEntry, error) {
	entries, err := loadMCPEntries()

	if err != nil {
		return mcpEntry{}, err
	}

	for _, entry := range entries {
		if entry.Name == name {
			return entry, nil
		}
	}

	return mcpEntry{}, fmt.Errorf("MCP server %q not found (run 'wingman mcp list')", name)
}

func mcpTarget(server mcp.ServerConfig) string {
	if server.URL != "" {
		return server.URL
	}

	return strings.Join(append([]string{server.Command}, server.Args...), " ")
}

func mcpAuthStatus(store *mcp.CredentialStore, server mcp.ServerConfig) string {
	if server.URL == "" {
		return "-"
	}

	for name := range server.Headers {
		if strings.EqualFold(name, "Authorization") {
			return "header"
		}
	}

	cred, err := store.Get(server.URL)

	if err != nil || cred == nil || cred.Token == nil {
		return "not logged in"
	}

	if cred.Token.Valid() || cred.Token.RefreshToken != "" {
		return "logged in"
	}

	return "expired"
}

func runMCPList(_ context.Context, cmd *cli.Command) error {
	entries, err := loadMCPEntries()

	if err != nil {
		return err
	}

	if len(entries) == 0 {
		fmt.Fprintln(cmd.Writer, "No MCP servers configured (run 'wingman mcp add --help')")
		return nil
	}

	store := mcp.DefaultCredentialStore()

	w := tabwriter.NewWriter(cmd.Writer, 0, 0, 2, ' ', 0)
	fmt.Fprintln(w, "NAME\tTYPE\tTARGET\tSCOPE\tAUTH")

	for _, entry := range entries {
		fmt.Fprintf(w, "%s\t%s\t%s\t%s\t%s\n", entry.Name, entry.Server.Kind(), mcpTarget(entry.Server), entry.Scope, mcpAuthStatus(store, entry.Server))
	}

	return w.Flush()
}

func runMCPGet(_ context.Context, cmd *cli.Command) error {
	entry, err := findMCPEntry(cmd.Args().First())

	if err != nil {
		return err
	}

	printMCPEntry(cmd.Writer, entry, mcp.DefaultCredentialStore())

	return nil
}

func printMCPEntry(w io.Writer, entry mcpEntry, store *mcp.CredentialStore) {
	server := entry.Server

	fmt.Fprintf(w, "%s\n", entry.Name)
	fmt.Fprintf(w, "  Scope:     %s (%s)\n", entry.Scope, entry.Path)
	fmt.Fprintf(w, "  Type:      %s\n", server.Kind())

	if server.URL != "" {
		fmt.Fprintf(w, "  URL:       %s\n", server.URL)

		for _, name := range slices.Sorted(maps.Keys(server.Headers)) {
			fmt.Fprintf(w, "  Header:    %s: %s\n", name, server.Headers[name])
		}

		if server.OAuth != nil && server.OAuth.ClientID != "" {
			fmt.Fprintf(w, "  Client ID: %s\n", server.OAuth.ClientID)
		}

		if server.OAuth != nil && server.OAuth.CallbackPort > 0 {
			fmt.Fprintf(w, "  Callback:  port %d\n", server.OAuth.CallbackPort)
		}

		fmt.Fprintf(w, "  Auth:      %s\n", mcpAuthStatus(store, server))
	} else {
		fmt.Fprintf(w, "  Command:   %s\n", mcpTarget(server))

		for _, name := range slices.Sorted(maps.Keys(server.Env)) {
			fmt.Fprintf(w, "  Env:       %s=%s\n", name, server.Env[name])
		}
	}
}

type mcpAddOptions struct {
	Scope   string
	NoLogin bool
}

func mcpAddOptionsFrom(cmd *cli.Command) (string, mcp.ServerConfig, mcpAddOptions, error) {
	opts := mcpAddOptions{Scope: cmd.String("scope"), NoLogin: cmd.Bool("no-login")}
	name, command := cmd.Args().First(), cmd.Args().Tail()
	url, transport := cmd.String("url"), cmd.String("transport")
	headers, env := cmd.StringSlice("header"), cmd.StringMap("env")
	clientID, callbackPort := cmd.String("client-id"), cmd.Int("callback-port")

	if name == "" || strings.ContainsAny(name, " /\\") {
		return "", mcp.ServerConfig{}, opts, fmt.Errorf("invalid server name %q", name)
	}

	if _, err := mcpConfigPath(opts.Scope); err != nil {
		return "", mcp.ServerConfig{}, opts, err
	}

	if url == "" && len(command) > 0 && isHTTPURL(command[0]) {
		if len(command) > 1 {
			return "", mcp.ServerConfig{}, opts, fmt.Errorf("unexpected arguments after the URL: %s", strings.Join(command[1:], " "))
		}

		url, command = command[0], nil
	}

	var server mcp.ServerConfig

	switch {
	case url != "" && len(command) > 0:
		return "", mcp.ServerConfig{}, opts, errors.New("specify either --url or a command, not both")

	case url != "":
		if !isHTTPURL(url) {
			return "", mcp.ServerConfig{}, opts, fmt.Errorf("invalid url %q", url)
		}

		if len(env) > 0 {
			return "", mcp.ServerConfig{}, opts, errors.New("--env only applies to stdio servers")
		}

		server.URL = url

		switch transport {
		case "", "http", "streamable-http", "streamable_http":
		case "sse":
			server.Transport = "sse"
		default:
			return "", mcp.ServerConfig{}, opts, fmt.Errorf("unknown transport %q (use http or sse)", transport)
		}

		for _, header := range headers {
			key, value, ok := strings.Cut(header, ":")

			if !ok || strings.TrimSpace(key) == "" {
				return "", mcp.ServerConfig{}, opts, fmt.Errorf("invalid header %q (expected \"Name: value\")", header)
			}

			if server.Headers == nil {
				server.Headers = map[string]string{}
			}

			server.Headers[strings.TrimSpace(key)] = strings.TrimSpace(value)
		}

		if clientID != "" || callbackPort > 0 {
			server.OAuth = &mcp.OAuthConfig{ClientID: clientID, CallbackPort: callbackPort}
		}

	case len(command) > 0:
		if transport != "" && transport != "stdio" {
			return "", mcp.ServerConfig{}, opts, fmt.Errorf("transport %q requires --url", transport)
		}

		if len(headers) > 0 || clientID != "" || callbackPort > 0 {
			return "", mcp.ServerConfig{}, opts, errors.New("--header, --client-id and --callback-port only apply to remote servers")
		}

		server.Command = command[0]
		server.Args = command[1:]

		server.Env = env

	default:
		return "", mcp.ServerConfig{}, opts, errors.New("specify a URL or a command after --")
	}

	return name, server, opts, nil
}

func isHTTPURL(value string) bool {
	return strings.HasPrefix(value, "http://") || strings.HasPrefix(value, "https://")
}

func runMCPAdd(ctx context.Context, cmd *cli.Command) error {
	name, server, opts, err := mcpAddOptionsFrom(cmd)

	if err != nil {
		return err
	}

	path, err := mcpConfigPath(opts.Scope)

	if err != nil {
		return err
	}

	if err := mcp.SaveServer(path, name, server); err != nil {
		return err
	}

	fmt.Fprintf(cmd.Writer, "Added MCP server %q to %s\n", name, path)

	if server.URL == "" || opts.NoLogin {
		return nil
	}

	if err := loginMCP(ctx, cmd, name, server, false, 0); err != nil {
		fmt.Fprintf(cmd.ErrWriter, "Warning: could not connect to %q: %v\n", name, err)
	}

	return nil
}

func runMCPRemove(_ context.Context, cmd *cli.Command) error {
	name := cmd.Args().First()
	scope := cmd.String("scope")
	scopes := []string{mcpScopeProject, mcpScopeGlobal}

	if scope != "" {
		scopes = []string{scope}
	}

	var removed bool

	for _, scope := range scopes {
		path, err := mcpConfigPath(scope)

		if err != nil {
			return err
		}

		ok, err := mcp.RemoveServer(path, name)

		if err != nil {
			return err
		}

		if ok {
			removed = true
			fmt.Fprintf(cmd.Writer, "Removed MCP server %q from %s\n", name, path)
		}
	}

	if !removed {
		return fmt.Errorf("MCP server %q not found", name)
	}

	return nil
}

func runMCPLogin(ctx context.Context, cmd *cli.Command) error {
	entry, err := findMCPEntry(cmd.Args().First())

	if err != nil {
		return err
	}

	return loginMCP(ctx, cmd, entry.Name, entry.Server, true, cmd.Int("callback-port"))
}

func loginMCP(ctx context.Context, cmd *cli.Command, name string, server mcp.ServerConfig, reauthenticate bool, callbackPort int) error {
	result, err := mcp.Login(ctx, server, mcp.LoginOptions{
		CallbackPort:   callbackPort,
		Reauthenticate: reauthenticate,
		Output:         cmd.ErrWriter,
	})

	if err != nil {
		return err
	}

	defer result.Session.Close()

	tools, err := result.Session.ListTools(ctx, nil)

	if err != nil {
		return err
	}

	switch {
	case result.Prompted:
		fmt.Fprintf(cmd.Writer, "Logged in to %q (%d tools available)\n", name, len(tools.Tools))
	default:
		fmt.Fprintf(cmd.Writer, "Connected to %q without login (%d tools available)\n", name, len(tools.Tools))
	}

	return nil
}

func runMCPLogout(_ context.Context, cmd *cli.Command) error {
	entry, err := findMCPEntry(cmd.Args().First())

	if err != nil {
		return err
	}

	if entry.Server.URL == "" {
		return fmt.Errorf("MCP server %q is not a remote server", entry.Name)
	}

	removed, err := mcp.DefaultCredentialStore().Delete(entry.Server.URL)

	if err != nil {
		return err
	}

	if !removed {
		fmt.Fprintf(cmd.Writer, "No stored credentials for %q\n", entry.Name)
		return nil
	}

	fmt.Fprintf(cmd.Writer, "Logged out of %q\n", entry.Name)

	return nil
}
