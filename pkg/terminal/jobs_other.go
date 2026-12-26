//go:build !darwin && !windows

package terminal

func waitForJobExec(int) {}
