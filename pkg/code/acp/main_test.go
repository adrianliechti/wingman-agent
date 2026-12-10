package acp

import (
	"os"
	"os/exec"
	"runtime"
	"testing"

	"github.com/adrianliechti/wingman-agent/internal/testenv"
)

const (
	warmUpEnv = "WINGMAN_ACP_CLIENT_WARM_UP"
	// homeEnv marks a process that runs under the Wingman home of the test run.
	homeEnv = "WINGMAN_ACP_CLIENT_TEST_HOME"
)

func TestMain(m *testing.M) {
	if runtime.GOOS == "windows" && os.Getenv(warmUpEnv) == "" {
		// The first child launch of a fresh test binary can stall for many
		// seconds while it is scanned; absorb that before tests with startup
		// deadlines re-execute it as an ACP agent.
		if exe, err := os.Executable(); err == nil {
			warm := exec.Command(exe, "-test.run=^$")
			warm.Env = append(os.Environ(), warmUpEnv+"=1")
			_ = warm.Run()
		}
	}
	if os.Getenv(homeEnv) != "" {
		// A test runs this binary again as an agent, in the home it already has.
		os.Exit(m.Run())
	}
	// An agent in this process records each prompt it takes under the Wingman
	// home.
	os.Setenv(homeEnv, "1")
	os.Exit(testenv.RunWithWingmanHome(m.Run))
}
