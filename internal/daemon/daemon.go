package daemon

import (
	"context"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/gorilla/websocket"

	"github.com/Omeraydognn/AgentSync/internal/protocol"
)

// Config configures the Local Edge Daemon.
type Config struct {
	WorkspaceRoot     string
	WorkspaceID       string
	InviteCode        string // Cryptographic team invite code (derives both opaque room ID and AES-256-GCM key)
	BranchScope       bool   // Scope workspace ID by active git branch to prevent cross-branch sync
	SyncCode          bool   // Opt-in plaintext code sync for private self-hosted servers (default false)
	E2EEKey           string // Optional manual team passphrase for AES-256-GCM E2EE
	ShareActivity     bool   // Show teammates what the agents on this machine are doing
	DisableE2EE       bool   // If true, disables E2EE live sync (strict metadata-only mode)
	Developer         string
	Agent             string
	ServerURL         string
	AuthToken         string
	SocketPath        string
	HeartbeatInterval time.Duration
	DebounceDuration  time.Duration
	Version           string
	Logger            *log.Logger
}

// Daemon is the Local Edge Daemon that bridges local AI agents (via MCP + IPC), the local
// filesystem, and the Central Coordination Server (WebSocket).
//
// Lock order: syncMu before outMu before mu.
type Daemon struct {
	cfg       Config
	baseWS    string
	nodeID    string
	e2eeKey   []byte
	logger    *log.Logger
	startedAt time.Time
	shadow    *ShadowPatcher
	ipcServer *IPCServer
	state     *stateStore
	gitRepo   atomic.Pointer[gitRepo] // nil outside a repository; only the sync worker moves it

	// syncMu makes "read a file, compare with its baseline, update either" one step.
	syncMu sync.Mutex

	// outMu orders publishing. outbox holds changes the server has not acknowledged yet.
	outMu  sync.Mutex
	outbox []protocol.PatchRecord

	mu            sync.RWMutex
	cancelFn      context.CancelFunc
	gitBranchName string
	gitHead       string // content of .git/HEAD that gitBranchName was read from
	offlineSince  time.Time
	wsConn        *websocket.Conn
	wsRoom        string // the room wsConn is registered in
	ready         bool   // registered and caught up
	epoch         string
	lastSeq       uint64
	tick          uint64
	lastErr       string // why the last connection or change failed
	warning       string // needs the user's attention
	pending       map[string]chan protocol.Envelope
	localLocks    map[string]protocol.SymbolLock
	knownPeers    map[string]protocol.ActiveAgent
	recentPatches []protocol.PatchRecord

	wsWriteMu sync.Mutex

	activity activityTracker // has its own lock, taken last

	dirtyMu   sync.Mutex
	dirty     map[string]struct{} // files to compare with their baseline
	lastDirty time.Time
	rescanAll bool
	wake      chan struct{}
	skipped   sync.Map // files already reported as too large
}

// New creates a new Local Edge Daemon.
func New(cfg Config) (*Daemon, error) {
	if cfg.WorkspaceRoot == "" {
		wd, err := os.Getwd()
		if err != nil {
			return nil, err
		}
		cfg.WorkspaceRoot = wd
	}
	absRoot, err := filepath.Abs(cfg.WorkspaceRoot)
	if err != nil {
		return nil, err
	}
	cfg.WorkspaceRoot = absRoot

	gitBranch := protocol.DetectGitBranch(absRoot)
	gitRemote := protocol.GitRemoteOrigin(absRoot)

	baseWS := cfg.WorkspaceID
	var e2eeKey []byte
	if strings.TrimSpace(cfg.InviteCode) != "" {
		roomID, key, err := protocol.DeriveFromInviteCode(cfg.InviteCode)
		if err != nil {
			return nil, fmt.Errorf("invalid invite code: %w", err)
		}
		if baseWS == "" {
			baseWS = roomID
		}
		if !cfg.DisableE2EE {
			e2eeKey = key
			if cfg.E2EEKey != "" {
				// The passphrase protects the code even if the invite code leaks.
				e2eeKey = protocol.DeriveE2EEKey(string(key), "", cfg.E2EEKey)
			}
		}
	} else {
		if baseWS == "" {
			baseWS = protocol.DeriveWorkspaceID(absRoot)
		}
		if !cfg.DisableE2EE {
			e2eeKey = protocol.DeriveE2EEKey(baseWS, gitRemote, cfg.E2EEKey)
		}
	}
	cfg.WorkspaceID = protocol.ScopedWorkspaceID(baseWS, gitBranch, cfg.BranchScope)

	if cfg.Developer == "" {
		cfg.Developer = os.Getenv("USER")
		if cfg.Developer == "" {
			cfg.Developer = "developer"
		}
	}
	if cfg.Agent == "" {
		cfg.Agent = "local-agent"
	}
	if cfg.SocketPath == "" {
		cfg.SocketPath = DefaultSocketPath(absRoot)
	}
	if cfg.HeartbeatInterval <= 0 {
		cfg.HeartbeatInterval = 15 * time.Second
	}
	if cfg.DebounceDuration <= 0 {
		cfg.DebounceDuration = 150 * time.Millisecond
	}
	logger := cfg.Logger
	if logger == nil {
		logger = log.Default()
	}

	if len(e2eeKey) == 0 && !cfg.SyncCode {
		logger.Printf("[daemon] no invite code or --key: only locks and summaries are shared, not code")
	}

	d := &Daemon{
		cfg:           cfg,
		baseWS:        baseWS,
		nodeID:        generateNodeID(cfg.Developer),
		gitBranchName: gitBranch,
		e2eeKey:       e2eeKey,
		logger:        logger,
		startedAt:     time.Now().UTC(),
		shadow:        NewShadowPatcher(absRoot),
		state:         newStateStore(absRoot),
		pending:       make(map[string]chan protocol.Envelope),
		localLocks:    make(map[string]protocol.SymbolLock),
		knownPeers:    make(map[string]protocol.ActiveAgent),
		dirty:         make(map[string]struct{}),
		wake:          make(chan struct{}, 1),
	}
	d.activity.run = newReqID()
	if cfg.ShareActivity {
		d.setActivitySharing(true)
	}
	d.ipcServer = NewIPCServer(cfg.SocketPath, d.handleIPC)
	return d, nil
}

// SocketPath returns the active local IPC endpoint.
func (d *Daemon) SocketPath() string { return d.cfg.SocketPath }

// NodeID returns the daemon's unique node identifier.
func (d *Daemon) NodeID() string { return d.nodeID }

func (d *Daemon) workspaceID() string {
	d.mu.RLock()
	defer d.mu.RUnlock()
	return d.cfg.WorkspaceID
}

func (d *Daemon) repo() *gitRepo { return d.gitRepo.Load() }

func (d *Daemon) branch() string {
	d.mu.RLock()
	defer d.mu.RUnlock()
	return d.gitBranchName
}

func (d *Daemon) setError(format string, args ...any) {
	msg := fmt.Sprintf(format, args...)
	d.logger.Printf("[daemon] %s", msg)
	d.mu.Lock()
	d.lastErr = msg
	d.mu.Unlock()
}

// Run starts the daemon and blocks until ctx is cancelled or something fatal happens. Only one
// daemon can run per workspace; a second one returns ErrAlreadyRunning.
func (d *Daemon) Run(ctx context.Context) error {
	runCtx, cancel := context.WithCancel(ctx)
	defer cancel()
	d.mu.Lock()
	d.cancelFn = cancel
	d.mu.Unlock()

	if err := d.ipcServer.Listen(); err != nil {
		return err
	}
	defer d.ipcServer.Close()

	stopLegacyDaemon(d.cfg.WorkspaceRoot)

	d.logger.Printf("[daemon] starting node=%s workspace=%s branch=%s root=%s socket=%s",
		d.nodeID, d.cfg.WorkspaceID, d.gitBranchName, d.cfg.WorkspaceRoot, d.cfg.SocketPath)

	// Watch first, then record baselines: a change in between is seen by the watcher.
	if r := openGitRepo(d.cfg.WorkspaceRoot); r != nil {
		d.gitHead = r.headFile()
		d.gitRepo.Store(r)
	} else if _, err := os.Stat(filepath.Join(d.cfg.WorkspaceRoot, ".git")); err == nil {
		d.setError("git does not work in %s, so .gitignore and branch switches are not honoured", d.cfg.WorkspaceRoot)
	}
	watcher, err := d.startWatcher()
	if err != nil {
		return fmt.Errorf("fs watcher: %w", err)
	}
	defer watcher.Close()
	d.resetBaselines()
	d.restoreState()

	errCh := make(chan error, 1)
	var wg sync.WaitGroup
	start := func(f func()) {
		wg.Add(1)
		go func() { defer wg.Done(); f() }()
	}
	start(func() {
		if err := d.ipcServer.Serve(runCtx); err != nil {
			errCh <- fmt.Errorf("ipc server: %w", err)
		}
	})
	start(func() { d.watchLoop(runCtx, watcher) })
	workerDone := make(chan struct{})
	start(func() { defer close(workerDone); d.syncLoop(runCtx) })
	start(func() { d.activityLoop(runCtx) })
	if d.cfg.ServerURL != "" {
		connCtx, stopConn := context.WithCancel(context.Background())
		defer stopConn()
		start(func() { d.runServerConnector(connCtx) })
		start(func() {
			// Send what is left before leaving.
			<-workerDone
			for i := 0; i < 50 && d.isServerConnected() && d.pendingChanges() > 0; i++ {
				time.Sleep(20 * time.Millisecond)
			}
			stopConn()
			d.closeWS()
		})
	}

	select {
	case <-runCtx.Done():
	case err = <-errCh:
	}
	cancel()
	d.ipcServer.StopListening()
	wg.Wait()
	d.saveState()
	return err
}
