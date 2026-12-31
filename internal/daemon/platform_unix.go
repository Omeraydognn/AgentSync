//go:build unix

package daemon

import (
	"encoding/hex"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"syscall"
)

// runtimeDir is a private directory: on Linux the temp dir is shared, and another user must not
// be able to connect to the socket or put a fake one in its place.
func runtimeDir() string {
	return filepath.Join(os.TempDir(), fmt.Sprintf("agentsync-%d", os.Getuid()))
}

// legacyEndpoint is where version 1.4 and older listened.
func legacyEndpoint(sum [32]byte) string {
	return filepath.Join(os.TempDir(), "agentsync-"+hex.EncodeToString(sum[:6])+".sock")
}

// lockFile takes an exclusive lock that the operating system drops when the process ends.
func lockFile(path string) (unlock func(), err error) {
	f, err := os.OpenFile(path, os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return nil, err
	}
	if err := syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		_ = f.Close()
		return nil, err
	}
	return func() { _ = f.Close() }, nil
}

// checkPrivateDir makes sure nobody else controls the directory of the default socket.
func checkPrivateDir(dir string) error {
	info, err := os.Lstat(dir)
	if err != nil {
		return err
	}
	if st, ok := info.Sys().(*syscall.Stat_t); ok && info.Name() == fmt.Sprintf("agentsync-%d", os.Getuid()) {
		if !info.IsDir() || int(st.Uid) != os.Getuid() || info.Mode().Perm()&0o077 != 0 {
			return fmt.Errorf("%s must be a directory owned by you with mode 0700", dir)
		}
	}
	return nil
}

// detach lets a child outlive the terminal it was started from.
func detach(cmd *exec.Cmd) { cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true} }
