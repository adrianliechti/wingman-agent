package agent

import (
	"os"
	"strings"

	"github.com/adrianliechti/wingman-agent/internal/feature"
	"github.com/adrianliechti/wingman-agent/pkg/harness"
	"github.com/adrianliechti/wingman-agent/pkg/harness/tool/shell"
)

// Options toggles code agent features; the zero value enables all tools with sandboxing.
type Options struct {
	// IsolateSessions disables single-client prompt routing fallbacks and keeps model
	// and effort changes scoped to the session where they were made.
	IsolateSessions bool

	DisableShell   bool
	DisableSandbox bool
	// Interpreter runs shell commands and hooks without starting programs, on the
	// filesystem that the workspace was opened with.
	Interpreter    shell.Interpreter
	SandboxNetwork bool
	// SandboxTemp lets sandboxed commands write /tmp and the per-user temporary
	// directory as well as their private one; WINGMAN_SANDBOX_TEMP=off turns it off.
	SandboxTemp bool
	// DisableSandboxLoopback is set by WINGMAN_SANDBOX_LOOPBACK=off.
	DisableSandboxLoopback bool
	// SandboxCredentials lets commands read credential stores and keep
	// authentication variables; WINGMAN_SANDBOX_CREDENTIALS=off withholds both.
	SandboxCredentials bool
	// Deprecated: The agent no longer offers built-in web search.
	DisableWebSearch bool
	// DisableBrowserAutomation prevents a host from sharing a browser tab with the agent.
	DisableBrowserAutomation bool
	// BrowserViewOnly lets the agent read a shared browser tab but not navigate, click or type.
	BrowserViewOnly bool
	// DisableComputerUse prevents a host from sharing a window or display with the agent.
	DisableComputerUse bool
	// ComputerViewOnly lets the agent see a shared window or display but not click or type.
	ComputerViewOnly bool
	// ComputerFunction is set by WINGMAN_COMPUTER_USE=function.
	ComputerFunction bool
	DisableVoice     bool

	// Empty role models are selected automatically from available models.
	ComplexModel    string
	UtilityModel    string
	TranscribeModel string
	RealtimeModel   string
}

// optionsFromEnvironment reads startup settings for DefaultConfig.
func optionsFromEnvironment() Options {
	return Options{
		DisableShell:             feature.Disabled(feature.Shell),
		DisableSandbox:           environmentSwitch("WINGMAN_SANDBOX") == "off",
		SandboxNetwork:           environmentEnabled("WINGMAN_SANDBOX_NETWORK"),
		SandboxTemp:              environmentSwitch("WINGMAN_SANDBOX_TEMP") != "off",
		DisableSandboxLoopback:   environmentSwitch("WINGMAN_SANDBOX_LOOPBACK") == "off",
		SandboxCredentials:       environmentSwitch("WINGMAN_SANDBOX_CREDENTIALS") != "off",
		DisableBrowserAutomation: feature.Disabled(feature.Browser),
		BrowserViewOnly:          !feature.BrowserInput(),
		DisableComputerUse:       feature.Disabled(feature.Computer),
		ComputerViewOnly:         !feature.ComputerInput(),
		ComputerFunction:         strings.EqualFold(strings.TrimSpace(os.Getenv("WINGMAN_COMPUTER_USE")), "function"),
		DisableVoice:             feature.Disabled(feature.Voice),
		ComplexModel:             harness.DefaultComplexModel(),
		UtilityModel:             harness.DefaultUtilityModel(),
		TranscribeModel:          harness.DefaultTranscribeModel(),
		RealtimeModel:            harness.DefaultRealtimeModel(),
	}
}

// environmentSwitch reads a setting that can be forced on or off; empty leaves the default.
func environmentSwitch(name string) string {
	switch strings.ToLower(strings.TrimSpace(os.Getenv(name))) {
	case "on", "true", "1", "yes", "enabled":
		return "on"
	case "off", "false", "0", "no", "disabled":
		return "off"
	}
	return ""
}

func environmentEnabled(name string) bool {
	switch strings.ToLower(strings.TrimSpace(os.Getenv(name))) {
	case "1", "true", "yes", "on":
		return true
	default:
		return false
	}
}
