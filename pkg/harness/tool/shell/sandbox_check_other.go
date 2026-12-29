//go:build !windows && !darwin

package shell

func platformSandboxCheck(workspace string, policy sandboxPolicy) error {
	_, _, err := platformSandboxCommand("/bin/sh", "true", workspace, policy)
	return err
}
