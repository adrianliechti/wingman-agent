package agent

import (
	"github.com/adrianliechti/wingman-agent/internal/feature"
	"github.com/adrianliechti/wingman-agent/internal/hostenv"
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

// shellOptions binds the session paths to the startup policy. Exec, scheduled
// scripts and child agents all derive their options from this one policy.
func (o Options) shellOptions(privateTemp string, writable []string) *shell.Options {
	return &shell.Options{
		Interpreter:        o.Interpreter,
		TempDir:            privateTemp,
		DisableSandbox:     o.DisableSandbox,
		Network:            o.SandboxNetwork,
		SharedTemp:         o.SandboxTemp,
		DisableLoopback:    o.DisableSandboxLoopback,
		ReadCredentials:    o.SandboxCredentials,
		ExtraWritableRoots: writable,
	}
}

// optionsFromEnvironment reads startup settings for DefaultConfig.
func optionsFromEnvironment() Options {
	models := hostenv.ModelDefaults()
	return Options{
		DisableShell:             feature.Disabled(feature.Shell),
		DisableSandbox:           feature.Disabled("SANDBOX"),
		SandboxNetwork:           feature.ExplicitlyEnabled("SANDBOX_NETWORK"),
		SandboxTemp:              !feature.Disabled("SANDBOX_TEMP"),
		DisableSandboxLoopback:   feature.Disabled("SANDBOX_LOOPBACK"),
		SandboxCredentials:       !feature.Disabled("SANDBOX_CREDENTIALS"),
		DisableBrowserAutomation: feature.Disabled(feature.Browser),
		BrowserViewOnly:          !feature.BrowserInput(),
		DisableComputerUse:       feature.Disabled(feature.Computer),
		ComputerViewOnly:         !feature.ComputerInput(),
		ComputerFunction:         feature.Value("COMPUTER_USE") == "function",
		DisableVoice:             feature.Disabled(feature.Voice),
		ComplexModel:             models.Complex,
		UtilityModel:             models.Utility,
		TranscribeModel:          models.Transcribe,
		RealtimeModel:            models.Realtime,
	}
}
