package terminal

import (
	"time"

	"golang.org/x/sys/unix"
)

// Bash can print a new job's PID while the forked child still has the
// shell's signal handlers. A SIGHUP forwarded then can be lost at exec.
// Inspect only this terminal and give new job leaders time to exec before
// hanging up the shell. A shell builtin may never exec, so bound the wait.
func waitForJobExec(shell int) {
	leader, err := unix.SysctlKinfoProc("kern.proc.pid", shell)
	if err != nil || leader.Eproc.Tdev == -1 {
		return
	}
	jobs, err := unix.SysctlKinfoProcSlice("kern.proc.tty", int(leader.Eproc.Tdev))
	if err != nil {
		return
	}
	const pExec = 0x00004000 // P_EXEC in Darwin's sys/proc.h
	deadline := time.Now().Add(25 * time.Millisecond)
	for i := range jobs {
		job := &jobs[i]
		for int(job.Eproc.Ppid) == shell && job.Eproc.Pgid == job.Proc.P_pid && job.Proc.P_flag&pExec == 0 {
			if time.Now().After(deadline) {
				return
			}
			time.Sleep(time.Millisecond)
			job, err = unix.SysctlKinfoProc("kern.proc.pid", int(job.Proc.P_pid))
			if err != nil {
				break
			}
		}
	}
}
