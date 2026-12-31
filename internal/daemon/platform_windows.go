package daemon

import (
	"encoding/binary"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"syscall"

	"golang.org/x/sys/windows"
)

// runtimeDir is below %LocalAppData%, which only the user, administrators and the system can
// open. Windows checks that when somebody connects to a socket in it.
func runtimeDir() string {
	base, err := os.UserCacheDir()
	if err != nil {
		base = os.TempDir() // also private to the user
	}
	return filepath.Join(base, "AgentSync", "run")
}

// legacyEndpoint is where version 1.4 and older listened: a port derived from the path, which
// every user of the computer could reach and two projects could share.
func legacyEndpoint(sum [32]byte) string {
	return fmt.Sprintf("tcp://127.0.0.1:%d", 49152+int(binary.BigEndian.Uint16(sum[:2])%16000))
}

// lockFile takes an exclusive lock that the operating system drops when the process ends.
func lockFile(path string) (unlock func(), err error) {
	f, err := os.OpenFile(path, os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return nil, err
	}
	const flags = windows.LOCKFILE_EXCLUSIVE_LOCK | windows.LOCKFILE_FAIL_IMMEDIATELY
	if err := windows.LockFileEx(windows.Handle(f.Fd()), flags, 0, 1, 0, new(windows.Overlapped)); err != nil {
		_ = f.Close()
		return nil, err
	}
	return func() { _ = f.Close() }, nil
}

func checkPrivateDir(string) error { return nil } // see runtimeDir

// detach lets a child outlive the console it was started from.
func detach(cmd *exec.Cmd) {
	const createNewProcessGroup, detachedProcess = 0x200, 0x8
	cmd.SysProcAttr = &syscall.SysProcAttr{CreationFlags: createNewProcessGroup | detachedProcess, HideWindow: true}
}
