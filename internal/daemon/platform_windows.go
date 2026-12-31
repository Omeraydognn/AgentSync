package daemon

import (
	"os/exec"
	"syscall"
)

// On Windows the daemon listens on a fixed loopback port, which only one process can bind.
func lockFile(string) (func(), error) { return func() {}, nil }

func checkPrivateDir(string) error { return nil }

// detach lets a child outlive the console it was started from.
func detach(cmd *exec.Cmd) {
	const createNewProcessGroup, detachedProcess = 0x200, 0x8
	cmd.SysProcAttr = &syscall.SysProcAttr{CreationFlags: createNewProcessGroup | detachedProcess, HideWindow: true}
}
