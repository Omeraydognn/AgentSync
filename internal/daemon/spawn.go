package daemon

import (
	"os"
	"os/exec"
	"path/filepath"
	"sync"
)

const maxLogBytes = 5 << 20

// LogPath returns the log file of the background daemon for a workspace.
func LogPath(workspaceRoot string) string {
	return filepath.Join(workspaceRoot, ".agentsync", "daemon.log")
}

// PrepareStateDir creates .agentsync, which holds the invite code, and keeps it out of git in
// every repository, whatever the repository's own .gitignore says.
func PrepareStateDir(workspaceRoot string) error {
	dir := filepath.Join(workspaceRoot, ".agentsync")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	return os.WriteFile(filepath.Join(dir, ".gitignore"), []byte("*\n"), 0o644)
}

// SpawnBackground starts `agentsync daemon` detached from this process. It is harmless if a
// daemon is already running: the new one exits.
func SpawnBackground(workspaceRoot string, extraArgs ...string) error {
	exe, err := os.Executable()
	if err != nil {
		return err
	}
	if err := PrepareStateDir(workspaceRoot); err != nil {
		return err
	}
	args := append([]string{"daemon", "--dir", workspaceRoot, "--log-file", LogPath(workspaceRoot)}, extraArgs...)
	cmd := exec.Command(exe, args...)
	detach(cmd)
	if err := cmd.Start(); err != nil {
		return err
	}
	go func() { _ = cmd.Wait() }() // do not leave a zombie if it exits before we do
	return nil
}

// RotatingLog is a log file that keeps one previous generation, so a daemon that runs for
// weeks cannot fill the disk.
type RotatingLog struct {
	mu   sync.Mutex
	path string
	f    *os.File
	size int64
}

// OpenRotatingLog opens path for appending.
func OpenRotatingLog(path string) (*RotatingLog, error) {
	l := &RotatingLog{path: path}
	return l, l.open()
}

func (l *RotatingLog) open() error {
	f, err := os.OpenFile(l.path, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600)
	if err != nil {
		return err
	}
	l.f, l.size = f, 0
	if info, err := f.Stat(); err == nil {
		l.size = info.Size()
	}
	return nil
}

func (l *RotatingLog) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.size > maxLogBytes {
		_ = l.f.Close()
		_ = os.Rename(l.path, l.path+".1")
		if err := l.open(); err != nil {
			return 0, err
		}
	}
	n, err := l.f.Write(p)
	l.size += int64(n)
	return n, err
}
