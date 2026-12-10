//go:build windows

package mcp

import (
	"os/exec"
	"unsafe"

	"golang.org/x/sys/windows"

	"github.com/adrianliechti/wingman-agent/internal/process"
)

// processGroup is a job object holding the server and what it starts; without one only the server can be stopped.
type processGroup struct {
	cmd *exec.Cmd
	job windows.Handle
}

func startProcessGroup(cmd *exec.Cmd) (*processGroup, error) {
	process.Hide(cmd)
	if err := cmd.Start(); err != nil {
		return nil, err
	}
	return &processGroup{cmd: cmd, job: assignJob(cmd.Process.Pid)}, nil
}

func assignJob(pid int) windows.Handle {
	job, err := windows.CreateJobObject(nil, nil)
	if err != nil {
		return 0
	}
	limits := windows.JOBOBJECT_EXTENDED_LIMIT_INFORMATION{}
	limits.BasicLimitInformation.LimitFlags = windows.JOB_OBJECT_LIMIT_KILL_ON_JOB_CLOSE
	if _, err := windows.SetInformationJobObject(job, windows.JobObjectExtendedLimitInformation, uintptr(unsafe.Pointer(&limits)), uint32(unsafe.Sizeof(limits))); err != nil {
		windows.CloseHandle(job)
		return 0
	}
	handle, err := windows.OpenProcess(windows.PROCESS_SET_QUOTA|windows.PROCESS_TERMINATE, false, uint32(pid))
	if err != nil {
		windows.CloseHandle(job)
		return 0
	}
	defer windows.CloseHandle(handle)
	if err := windows.AssignProcessToJobObject(job, handle); err != nil {
		windows.CloseHandle(job)
		return 0
	}
	return job
}

func (g *processGroup) alive() bool {
	if g.job == 0 {
		return false
	}
	// JOBOBJECT_BASIC_ACCOUNTING_INFORMATION is fixed-size, also on 32-bit.
	var accounting struct {
		TotalUserTime, TotalKernelTime, PeriodUserTime, PeriodKernelTime int64
		PageFaults, TotalProcesses, ActiveProcesses, TerminatedProcesses uint32
	}
	if err := windows.QueryInformationJobObject(g.job, windows.JobObjectBasicAccountingInformation, uintptr(unsafe.Pointer(&accounting)), uint32(unsafe.Sizeof(accounting)), nil); err != nil {
		return false
	}
	return accounting.ActiveProcesses > 0
}

// Windows has no SIGTERM for console processes without a window.
func (g *processGroup) terminate() {
	g.kill()
}

func (g *processGroup) kill() {
	if g.job != 0 {
		_ = windows.TerminateJobObject(g.job, 1)
		return
	}
	_ = g.cmd.Process.Kill()
}

func (g *processGroup) release() {
	if g.job != 0 {
		windows.CloseHandle(g.job)
	}
}
