package changes

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"

	"github.com/adrianliechti/go-cli/shlex"
	"github.com/go-git/go-git/v6/config"
	"github.com/go-git/go-git/v6/plumbing/client"
	"github.com/go-git/go-git/v6/plumbing/transport"
	githttp "github.com/go-git/go-git/v6/plumbing/transport/http"
	"github.com/go-git/go-git/v6/x/plugin"

	"github.com/adrianliechti/wingman-agent/internal/process"
)

// withLogin runs an operation on a remote of the repository.
func (m *Manager) withLogin(ctx context.Context, remoteName string, operation func([]client.Option) error) error {
	cfg, err := m.repo.Config()
	if err != nil {
		return fmt.Errorf("read Git configuration: %w", err)
	}
	remote := cfg.Remotes[remoteName]
	if remote == nil || len(remote.URLs) == 0 {
		return fmt.Errorf("remote %q has no URL", remoteName)
	}
	if !plain(m.fsys) {
		// The file transport can open host repositories. SSH can use host
		// keys and an agent. HTTP(S) is usable without either capability.
		for _, address := range remote.URLs {
			endpoint, err := transport.ParseURL(address)
			if err != nil || endpoint.Host == "" || (endpoint.Scheme != "http" && endpoint.Scheme != "https") {
				return fmt.Errorf("remote %q requires a native Git transport: %w", remoteName, errors.ErrUnsupported)
			}
		}
		// Never consult the user's credential helpers for a virtual repository.
		return operation(nil)
	}
	return withLogin(ctx, cfg, remote.URLs[0], operation)
}

// withLogin runs an operation on the repository at address. Like Git, it looks
// for a saved login only once the server wants one: some helpers open a sign-in
// window, and one that fails must not keep a public repository away.
//
// It bridges go-git with the credential helpers already configured for the
// user's Git installation. Repository traffic still goes through go-git; only
// the lookup is delegated to the helper. local is the configuration of the
// repository, if there is one.
func withLogin(ctx context.Context, local *config.Config, address string, operation func([]client.Option) error) error {
	err := operation(nil)
	if !errors.Is(err, transport.ErrAuthenticationRequired) {
		return err
	}
	auth, authErr := savedLogin(ctx, local, address)
	if authErr != nil || len(auth) == 0 {
		return errors.Join(err, authErr)
	}
	return operation(auth)
}

// credentialSettings returns the Git configurations that apply, the most
// specific last. Merged, as go-git offers them, they lack the sections it does
// not use itself, such as credential.
func credentialSettings(local *config.Config) ([]*config.Config, error) {
	source, err := plugin.Get(plugin.ConfigLoader())
	if err != nil {
		return nil, err
	}
	var settings []*config.Config
	for _, scope := range []config.Scope{config.SystemScope, config.GlobalScope} {
		storer, err := source.Load(scope)
		if err != nil {
			return nil, fmt.Errorf("read Git configuration: %w", err)
		}
		cfg, err := storer.Config()
		if err != nil {
			return nil, fmt.Errorf("read Git configuration: %w", err)
		}
		settings = append(settings, cfg)
	}
	if local != nil {
		settings = append(settings, local)
	}
	return settings, nil
}

func savedLogin(ctx context.Context, local *config.Config, address string) ([]client.Option, error) {
	endpoint, err := transport.ParseURL(address)
	if err != nil {
		return nil, fmt.Errorf("parse remote URL: %w", err)
	}
	if endpoint.Scheme != "http" && endpoint.Scheme != "https" {
		// SSH transport uses go-git's default SSH-agent authentication and
		// known_hosts verification when no client options are specified.
		return nil, nil
	}
	if password, _ := endpoint.User.Password(); password != "" {
		username := endpoint.User.Username()
		if username == "" {
			username = "git"
		}
		return []client.Option{client.WithHTTPAuth(&githttp.BasicAuth{Username: username, Password: password})}, nil
	}

	settings, err := credentialSettings(local)
	if err != nil {
		return nil, err
	}
	helperCfg := credentialConfigForEndpoint(settings, endpoint)
	if len(helperCfg.helpers) == 0 {
		helperCfg.helpers = installedSystemCredentialHelpers()
	}
	if len(helperCfg.helpers) == 0 {
		return nil, nil
	}
	credential, err := fillCredential(ctx, endpoint, helperCfg)
	if err != nil {
		return nil, err
	}
	if credential.password == "" {
		return nil, nil
	}
	username := credential.username
	if username == "" {
		username = endpoint.User.Username()
	}
	if username == "" {
		username = "git"
	}
	return []client.Option{client.WithHTTPAuth(&githttp.BasicAuth{Username: username, Password: credential.password})}, nil
}

type gitCredentialConfig struct {
	helpers     []string
	username    string
	useHTTPPath bool
}

type gitCredential struct {
	username string
	password string
}

func credentialConfigForEndpoint(settings []*config.Config, endpoint *url.URL) gitCredentialConfig {
	result := gitCredentialConfig{}
	for _, cfg := range settings {
		if cfg.Raw == nil {
			continue
		}
		section := cfg.Raw.Section("credential")
		applyCredentialOptions(&result, section.Options.GetAll("helper"), section.Options.Get("username"), section.Options.Get("useHttpPath"))
		for _, subsection := range section.Subsections {
			if credentialScopeMatches(subsection.Name, endpoint) {
				applyCredentialOptions(&result, subsection.Options.GetAll("helper"), subsection.Options.Get("username"), subsection.Options.Get("useHttpPath"))
			}
		}
	}
	return result
}

func applyCredentialOptions(result *gitCredentialConfig, helpers []string, username, useHTTPPath string) {
	for _, helper := range helpers {
		if helper == "" {
			result.helpers = nil
			continue
		}
		result.helpers = append(result.helpers, helper)
	}
	if username != "" {
		result.username = username
	}
	if value, err := strconv.ParseBool(useHTTPPath); err == nil {
		result.useHTTPPath = value
	}
}

func credentialScopeMatches(scope string, endpoint *url.URL) bool {
	wanted, err := transport.ParseURL(scope)
	if err != nil || wanted.Scheme != endpoint.Scheme || !strings.EqualFold(wanted.Hostname(), endpoint.Hostname()) {
		return false
	}
	if wanted.User.Username() != "" && wanted.User.Username() != endpoint.User.Username() {
		return false
	}
	if wanted.Port() != "" && wanted.Port() != endpoint.Port() {
		return false
	}
	if wanted.Path != "" {
		wantedPath := strings.Trim(strings.TrimPrefix(wanted.Path, "/"), "/")
		endpointPath := strings.Trim(strings.TrimPrefix(endpoint.Path, "/"), "/")
		if endpointPath != wantedPath && !strings.HasPrefix(endpointPath, wantedPath+"/") {
			return false
		}
	}
	return true
}

func fillCredential(ctx context.Context, endpoint *url.URL, cfg gitCredentialConfig) (gitCredential, error) {
	if len(cfg.helpers) == 0 {
		return gitCredential{}, nil
	}
	credential := gitCredential{username: cfg.username}
	var helperErrors []error
	for _, helper := range cfg.helpers {
		inputCfg := cfg
		inputCfg.username = credential.username
		input := credentialInput(endpoint, inputCfg)
		output, err := runCredentialHelper(ctx, helper, input)
		if err != nil {
			helperErrors = append(helperErrors, err)
			continue
		}
		result, quit := parseCredential(output)
		if result.username != "" {
			credential.username = result.username
		}
		if result.password != "" {
			credential.password = result.password
		}
		if credential.username != "" && credential.password != "" {
			return credential, nil
		}
		if quit {
			break
		}
	}
	if len(helperErrors) == len(cfg.helpers) {
		return gitCredential{}, fmt.Errorf("Git credential lookup failed: %w", errors.Join(helperErrors...))
	}
	return credential, nil
}

func installedSystemCredentialHelpers() []string {
	candidates := []string{}
	switch runtime.GOOS {
	case "darwin":
		candidates = []string{"osxkeychain"}
	case "windows":
		candidates = []string{"manager-core", "manager"}
	case "linux":
		candidates = []string{"libsecret"}
	}
	for _, helper := range candidates {
		if path, err := findCredentialHelper("git-credential-" + helper); err == nil {
			return []string{path}
		}
	}
	return nil
}

func credentialInput(endpoint *url.URL, cfg gitCredentialConfig) string {
	var input strings.Builder
	fmt.Fprintf(&input, "protocol=%s\n", endpoint.Scheme)
	fmt.Fprintf(&input, "host=%s\n", endpoint.Host)
	username := endpoint.User.Username()
	if username == "" {
		username = cfg.username
	}
	if username != "" {
		fmt.Fprintf(&input, "username=%s\n", username)
	}
	if cfg.useHTTPPath && endpoint.Path != "" {
		fmt.Fprintf(&input, "path=%s\n", strings.TrimPrefix(endpoint.Path, "/"))
	}
	input.WriteByte('\n')
	return input.String()
}

func parseCredential(output []byte) (gitCredential, bool) {
	credential := gitCredential{}
	quit := false
	for line := range strings.SplitSeq(string(output), "\n") {
		key, value, ok := strings.Cut(strings.TrimSuffix(line, "\r"), "=")
		if !ok {
			continue
		}
		switch key {
		case "username":
			credential.username = value
		case "password":
			credential.password = value
		case "quit":
			quit, _ = strconv.ParseBool(value)
		}
	}
	return credential, quit
}

func runCredentialHelper(ctx context.Context, helper, input string) ([]byte, error) {
	helper = strings.TrimSpace(helper)
	var cmd *exec.Cmd
	if script, ok := strings.CutPrefix(helper, "!"); ok {
		// Only an explicitly configured script needs a shell. Named helpers
		// run directly, including installations without the Git CLI.
		shell, err := exec.LookPath("sh")
		if err != nil {
			return nil, errors.New("Git credential helper scripts require a POSIX-compatible shell")
		}
		cmd = exec.CommandContext(ctx, shell, "-c", script+` "$@"`, "git-credential-helper", "get")
	} else {
		args := []string{helper}
		if info, err := os.Stat(helper); !filepath.IsAbs(helper) || err != nil || info.IsDir() {
			// Git uses sh quoting for helper arguments even on Windows.
			args, err = shlex.Split(helper, true)
			if err != nil || len(args) == 0 || args[0] == "" {
				return nil, errors.New("invalid Git credential helper")
			}
		}
		name := args[0]
		if !filepath.IsAbs(name) {
			if strings.ContainsAny(name, `/\`) {
				return nil, errors.New("credential helper paths must be absolute")
			}
			name = "git-credential-" + name
		}
		program, err := findCredentialHelper(name)
		if err != nil {
			return nil, errors.New("Git credential helper was not found")
		}
		cmd = exec.CommandContext(ctx, program, append(args[1:], "get")...)
	}
	process.Hide(cmd)
	cmd.Stdin = strings.NewReader(input)
	return credentialHelperOutput(cmd)
}

func credentialHelperOutput(cmd *exec.Cmd) ([]byte, error) {
	var stdout bytes.Buffer
	cmd.Stdout = &stdout
	if err := cmd.Run(); err != nil {
		return nil, fmt.Errorf("Git credential helper failed: %w", err)
	}
	return stdout.Bytes(), nil
}

func findCredentialHelper(program string) (string, error) {
	if strings.ContainsAny(program, `/\\`) {
		if info, err := os.Stat(program); err == nil && !info.IsDir() {
			return program, nil
		}
		return "", fmt.Errorf("Git credential helper %q was not found", program)
	}
	if path, err := exec.LookPath(program); err == nil {
		return path, nil
	}

	dirs := []string{
		"/usr/libexec/git-core",
		"/usr/local/libexec/git-core",
		"/opt/homebrew/libexec/git-core",
		"/Library/Developer/CommandLineTools/usr/libexec/git-core",
		"/Applications/Xcode.app/Contents/Developer/usr/libexec/git-core",
	}
	if runtime.GOOS == "windows" {
		for _, prefix := range []string{os.Getenv("ProgramFiles"), os.Getenv("LOCALAPPDATA")} {
			if filepath.IsAbs(prefix) {
				dirs = append(dirs, filepath.Join(prefix, "Git", "mingw64", "libexec", "git-core"))
			}
		}
	}
	for _, dir := range dirs {
		candidate := filepath.Join(dir, program)
		if runtime.GOOS == "windows" {
			candidate += ".exe"
		}
		if info, err := os.Stat(candidate); err == nil && !info.IsDir() {
			return candidate, nil
		}
	}
	return "", fmt.Errorf("Git credential helper %q was not found", program)
}
