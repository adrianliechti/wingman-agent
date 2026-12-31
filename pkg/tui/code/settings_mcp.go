package code

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"os"
	"slices"
	"strings"
	"time"

	"github.com/adrianliechti/wingman-agent/internal/browser"
	"github.com/adrianliechti/wingman-agent/pkg/code"
	"github.com/adrianliechti/wingman-agent/pkg/mcp"
)

const mcpLoginTimeout = 10 * time.Minute

// mcpChanged runs on any goroutine, which must not wait for the input loop.
func (a *App) mcpChanged() {
	a.requestRender()
	go a.post(func() {
		if a.popup != nil && a.popup.showsMCP {
			a.refreshPicker()
			a.invalidate()
		}
	})
}

// showMCPSettings lists the servers, with the cursor on one of them.
func (a *App) showMCPSettings(from pickerPath, name string) {
	title := from.join("mcp")
	var menu settingsMenu
	for _, server := range a.agent.Workspace().MCPServers() {
		_, state, _ := mcpStateLabel(server.State)
		menu.add(PopupItem{ID: "server:" + server.Name, Label: server.Name, Value: state, Detail: server.Target, Group: server.Scope}, func() {
			a.showMCPServer(pickerPath{title, func() { a.showMCPSettings(from, server.Name) }}, server.Name)
		})
	}
	menu.add(PopupItem{ID: "add:remote", Label: "Add a remote server", Detail: "by its URL"}, func() { a.addMCPServer(from, true) })
	menu.add(PopupItem{ID: "add:local", Label: "Add a local server", Detail: "by the command that starts it"}, func() { a.addMCPServer(from, false) })
	popup := a.showSettingsMenu(title, menu, from.back)
	popup.showsMCP = true
	popup.refresh = func() { a.showMCPSettings(from, name) }
	if name != "" {
		popup.SelectID("server:" + name)
	}
}

func (a *App) showMCPServer(from pickerPath, name string) {
	workspace := a.agent.Workspace()
	servers := workspace.MCPServers()
	i := slices.IndexFunc(servers, func(s code.MCPServer) bool { return s.Name == name })
	if i < 0 {
		from.back()
		return
	}
	server := servers[i]
	reopen := func() { a.showMCPServer(from, name) }
	var menu settingsMenu
	if server.State == mcp.StateLoginRequired || server.Login != nil {
		menu.add(PopupItem{ID: "login", Label: "Sign in", Detail: "in your browser"}, func() { a.loginMCPServer(name, reopen) })
	}
	if len(server.Tools) > 0 {
		menu.add(PopupItem{ID: "tools", Label: "Show tools", Detail: "of every server"}, a.showMCPServers)
	}
	if server.Enablement.Enabled() {
		menu.add(PopupItem{ID: "reconnect", Label: "Reconnect"}, func() {
			a.runSettingsForm(func(f *settingsForm) (string, error) {
				ctx, cancel := f.busy("Connecting to " + name + "…")
				defer cancel()
				if server.State == mcp.StateUnapproved {
					if err := workspace.ForgetMCPDenials(ctx); err != nil {
						return "", err
					}
				}
				err := workspace.RestartMCPServer(name)
				a.connectMCP(workspace)
				return "", err
			}, reopen)
		})
	}
	label, enable := "Turn off", false
	if !server.Enablement.Enabled() {
		label, enable = "Turn on", true
	}
	menu.add(PopupItem{ID: "enable", Label: label, Detail: "for this project"}, func() {
		a.runSettingsForm(func(*settingsForm) (string, error) {
			enablement := server.Enablement
			enablement.Workspace = &enable
			err := workspace.SetMCPEnablement(name, enablement)
			a.connectMCP(workspace)
			return "", err
		}, reopen)
	})
	// The servers of plugins have no file to remove them from.
	if path, err := workspace.MCPConfigPath(server.Scope); err == nil {
		menu.add(PopupItem{ID: "remove", Label: "Remove", Detail: "from " + path}, func() {
			a.runSettingsForm(func(f *settingsForm) (string, error) {
				f.confirm("Remove the MCP server "+name+" from "+path+"?", "Remove it")
				if f.err != nil {
					return "", f.err
				}
				if _, err := mcp.RemoveServer(path, name); err != nil {
					return "", err
				}
				err := workspace.ReloadMCP()
				a.connectMCP(workspace) // one of the same name may take its place
				return "Removed " + name, err
			}, reopen)
		})
	}
	popup := a.showSettingsMenu(from.join(name), menu, from.back)
	popup.showsMCP = true
	popup.refresh = reopen
	server.Tools = nil
	popup.header = append(mcpServerLines([]code.MCPServer{server}, a.width()), "")
}

// connectMCP goes on in the background. The servers show how it went.
func (a *App) connectMCP(workspace *code.Workspace) {
	go func() {
		// Not cancelled afterwards, as the connections may depend on it.
		ctx, _ := a.untilQuit()
		_ = workspace.InitMCP(ctx, a)
	}()
}

func (a *App) addMCPServer(from pickerPath, remote bool) {
	workspace := a.agent.Workspace()
	added := ""
	a.runSettingsForm(func(f *settingsForm) (string, error) {
		var server mcp.ServerConfig
		var suggested string
		if remote {
			server, suggested = askRemoteMCPServer(f)
		} else {
			server, suggested = askLocalMCPServer(f)
		}
		name := f.line(lineQuestion{prompt: "Name of the MCP server", placeholder: "name", text: suggested}, func(name string) error {
			if strings.ContainsAny(name, " \t\r\n/\\") {
				return errors.New("Use a name without spaces or slashes")
			}
			if slices.ContainsFunc(workspace.MCPServers(), func(s code.MCPServer) bool { return s.Name == name }) {
				return fmt.Errorf("An MCP server named %q already exists", name)
			}
			return nil
		})
		if f.err != nil {
			return "", f.err
		}
		if err := saveMCPServer(workspace, name, server); err != nil {
			return "", err
		}
		added = name
		err := workspace.ReloadMCP()
		a.connectMCP(workspace)
		return "Added " + name, err
	}, func() {
		if added == "" {
			a.showMCPSettings(from, "")
			return
		}
		a.showMCPServer(pickerPath{from.join("mcp"), func() { a.showMCPSettings(from, added) }}, added)
	})
}

func askRemoteMCPServer(f *settingsForm) (server mcp.ServerConfig, suggested string) {
	server.URL = f.line(lineQuestion{prompt: "URL of the MCP server", placeholder: "https://mcp.example.com/mcp"}, checkWebAddress)
	switch f.choose("How do you sign in to it?",
		PopupItem{ID: "none", Label: "In the browser, or not at all", Detail: "sign in afterwards if it asks"},
		PopupItem{ID: "token", Label: "With an access token", Detail: "sent as Authorization: Bearer"},
		PopupItem{ID: "header", Label: "With another header", Detail: "such as X-API-Key"}) {
	case "token":
		token := f.line(lineQuestion{prompt: "Access token", placeholder: "token", secret: true}, nil)
		server.Headers = map[string]string{"Authorization": "Bearer " + token}
	case "header":
		key := f.line(lineQuestion{prompt: "Name of the header", placeholder: "X-API-Key"}, func(key string) error {
			if strings.ContainsAny(key, ": \t\r\n") {
				return errors.New("Enter only the name, without a colon or spaces")
			}
			return nil
		})
		server.Headers = map[string]string{key: f.line(lineQuestion{prompt: "Value of " + key, placeholder: "value", secret: true}, nil)}
	}
	if u, err := url.Parse(server.URL); err == nil {
		suggested = serverName(u.Hostname())
	}
	return server, suggested
}

func askLocalMCPServer(f *settingsForm) (server mcp.ServerConfig, suggested string) {
	line := f.line(lineQuestion{
		prompt:      "Command that starts the MCP server. NAME=value in front sets its environment.",
		placeholder: "TOKEN=… npx -y my-server",
	}, func(line string) error {
		_, _, err := splitCommand(line)
		return err
	})
	if f.err != nil {
		return server, ""
	}
	env, words, _ := splitCommand(line)
	server.Env, server.Command, server.Args = env, words[0], words[1:]
	program := words[0]
	if slices.Contains([]string{"npx", "bunx", "uvx"}, program) {
		if i := slices.IndexFunc(server.Args, func(arg string) bool { return !strings.HasPrefix(arg, "-") }); i >= 0 {
			program = server.Args[i]
		}
	}
	return server, serverName(program)
}

// saveMCPServer adds a personal server.
func saveMCPServer(workspace *code.Workspace, name string, server mcp.ServerConfig) error {
	path, err := workspace.MCPConfigPath("global")
	if err != nil {
		return err
	}
	config, err := mcp.LoadConfig(path)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	if err == nil {
		if _, ok := config.Servers[name]; ok {
			return fmt.Errorf("an MCP server named %q already exists in %s", name, path)
		}
		// Loading drops a server identical to another, so it would never show up.
		for other, existing := range config.Servers {
			if len(mcp.Dedup(map[string]mcp.ServerConfig{other: existing, name: server}, nil)) > 0 {
				return fmt.Errorf("MCP server %q already has this configuration", other)
			}
		}
	}
	// A decision about a removed server of that name does not carry over.
	if err := workspace.SetMCPEnablement(name, code.MCPEnablement{}); err != nil {
		return err
	}
	return mcp.SaveServer(path, name, server)
}

// serverName suggests linear for mcp.linear.app and files for
// @example/server-files@latest.
func serverName(text string) string {
	text = text[strings.LastIndexAny(text, `/\`)+1:]
	text, _, _ = strings.Cut(text, "@")
	parts := strings.Split(text, ".")
	if len(parts) > 1 {
		parts = parts[:len(parts)-1]
	}
	name := parts[len(parts)-1]
	for _, prefix := range []string{"mcp-", "server-"} {
		name = strings.TrimPrefix(name, prefix)
	}
	for _, suffix := range []string{"-mcp", "-server", "-mcp"} {
		name = strings.TrimSuffix(name, suffix)
	}
	return cmp.Or(name, "server")
}

// splitCommand reads words like a shell does, but without expansions. A
// backslash only escapes what needs it, since Windows paths have them too.
func splitCommand(line string) (env map[string]string, words []string, err error) {
	var word strings.Builder
	quote, started := rune(0), false
	runes := []rune(line)
	for i := 0; i < len(runes); i++ {
		r := runes[i]
		switch {
		case r == '\\' && quote != '\'' && i+1 < len(runes) && strings.ContainsRune(` "'\`, runes[i+1]):
			i++
			word.WriteRune(runes[i])
			started = true
		case quote != 0 && r == quote:
			quote = 0
		case quote != 0:
			word.WriteRune(r)
		case r == '\'' || r == '"':
			quote, started = r, true
		case r == ' ' || r == '\t' || r == '\n':
			if started {
				words = append(words, word.String())
				word.Reset()
				started = false
			}
		default:
			word.WriteRune(r)
			started = true
		}
	}
	if quote != 0 {
		return nil, nil, errors.New("The command has an open quote")
	}
	if started {
		words = append(words, word.String())
	}
	for len(words) > 0 {
		name, value, ok := strings.Cut(words[0], "=")
		if !ok || name == "" || strings.ContainsAny(name, `/\.-`) {
			break
		}
		if env == nil {
			env = map[string]string{}
		}
		env[name] = value
		words = words[1:]
	}
	if len(words) == 0 || words[0] == "" {
		return nil, nil, errors.New("Enter a command")
	}
	return env, words, nil
}

// loginMCPServer also shows the address to sign in at. A browser on another
// computer ends at an address that only works here, which the user can paste.
func (a *App) loginMCPServer(name string, done func()) {
	workspace := a.agent.Workspace()
	a.runSettingsForm(func(f *settingsForm) (string, error) {
		servers, _ := workspace.MCP.Configured()
		ctx, cancel := context.WithTimeout(f.ctx, mcpLoginTimeout)
		defer cancel()
		address := make(chan string, 2) // it may register and ask again
		finished := make(chan error, 1)
		go func() {
			result, err := mcp.Login(ctx, servers[name], mcp.LoginOptions{OpenURL: func(url string) error {
				select {
				case address <- url:
				default:
				}
				return browserOpen(url)
			}})
			if err == nil {
				_ = result.Session.Close()
			}
			finished <- err
			cancel() // which ends the question
		}()
		var err error
		select {
		case err = <-finished:
		case target := <-address:
			question := lineQuestion{
				prompt:      "Sign in to " + name + " in your browser, or at\n\n" + target + "\n\nIf that browser is on another computer, paste the address where it ends here.",
				placeholder: "http://127.0.0.1…",
			}
			asked := &settingsForm{app: a, ctx: ctx}
			asked.line(question, func(answer string) error { return followCallback(ctx, target, answer) })
			if asked.err != nil && ctx.Err() == nil {
				return "", asked.err
			}
			err = <-finished
		}
		if err != nil {
			return "", mcp.Redact(err)
		}
		a.connectMCP(workspace)
		return "Signed in to " + name, nil
	}, done)
}

var browserOpen = browser.Open

// followCallback visits the pasted address if it is the one that the login
// waits at, and no other.
func followCallback(ctx context.Context, login, pasted string) error {
	parsed, err := url.Parse(login)
	if err != nil {
		return err
	}
	want, err := url.Parse(parsed.Query().Get("redirect_uri"))
	if err != nil {
		return err
	}
	got, err := url.Parse(strings.TrimSpace(pasted))
	if err != nil || want.Host == "" || got.Scheme != want.Scheme || got.Host != want.Host || got.Path != want.Path {
		return fmt.Errorf("The address must start with %s", want)
	}
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, got.String(), nil)
	if err != nil {
		return err
	}
	response, err := http.DefaultClient.Do(request)
	if err != nil {
		return errors.New("The sign-in no longer waits for this address")
	}
	return response.Body.Close()
}
