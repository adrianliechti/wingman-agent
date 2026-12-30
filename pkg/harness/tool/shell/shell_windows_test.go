//go:build windows

package shell_test

import (
	"context"
	"syscall"
	"testing"

	. "github.com/adrianliechti/wingman-agent/pkg/harness/tool/shell"
	"golang.org/x/sys/windows"
)

func TestCommandSuppressesConsoleWindow(t *testing.T) {
	cmd := Command(context.Background(), "Write-Output ok", t.TempDir())

	if cmd.SysProcAttr == nil {
		t.Fatal("Command did not create process attributes")
	}
	if cmd.SysProcAttr.CreationFlags&windows.CREATE_NO_WINDOW == 0 {
		t.Fatal("Command did not set CREATE_NO_WINDOW")
	}
	if cmd.SysProcAttr.CreationFlags&syscall.CREATE_NEW_PROCESS_GROUP == 0 {
		t.Fatal("Command did not set CREATE_NEW_PROCESS_GROUP")
	}
}

func TestPowerShellKeepsTheExitCode(t *testing.T) {
	for command, want := range map[string]int{
		"cmd.exe /c 'exit /b 2'":                    2,
		"cmd.exe /c 'exit /b 2' # comment":          2,
		"cmd.exe /c 'exit /b 2'; Write-Output done": 0,
		"exit 3":                            3,
		"Write-Output done":                 0,
		"Get-Item C:\\missing-wingman-file": 1,
	} {
		cmd := Command(t.Context(), command, t.TempDir())
		_ = cmd.Run()
		if got := cmd.ProcessState.ExitCode(); got != want {
			t.Errorf("%s: exit code %d, want %d", command, got, want)
		}
	}
}
