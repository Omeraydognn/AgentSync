package daemon

import (
	"context"
	"errors"
	"fmt"
	"math/rand/v2"
	"net/http"
	"os"
	"strings"
	"time"

	"github.com/gorilla/websocket"

	"github.com/Omeraydognn/AgentSync/internal/protocol"
)

const (
	// The server pings every 20 seconds. Without this deadline a connection that died
	// silently (sleeping laptop, NAT timeout) would look alive for many minutes.
	readTimeout      = 60 * time.Second
	writeTimeout     = 15 * time.Second
	requestTimeout   = 8 * time.Second
	maxServerMessage = 8 << 20
	maxBackoff       = 30 * time.Second
	// maxLockAge matches the server's limit on how long a lock can be kept alive.
	maxLockAge = 10 * time.Minute
)

func (d *Daemon) isServerConnected() bool {
	d.mu.RLock()
	defer d.mu.RUnlock()
	return d.ready
}

func (d *Daemon) runServerConnector(ctx context.Context) {
	backoff := 500 * time.Millisecond
	for ctx.Err() == nil {
		wasReady, err := d.connectAndServeWS(ctx)
		if ctx.Err() != nil {
			return
		}
		if wasReady {
			backoff = 500 * time.Millisecond
		}
		// Random delays keep a whole team from reconnecting in the same instant.
		wait := time.Duration((0.5 + rand.Float64()) * float64(backoff))
		d.setError("not connected to the server: %v; retrying in %s", err, wait.Round(100*time.Millisecond))
		select {
		case <-ctx.Done():
			return
		case <-time.After(wait):
		}
		backoff = min(backoff*2, maxBackoff)
	}
}

func (d *Daemon) connectAndServeWS(ctx context.Context) (wasReady bool, err error) {
	headers := http.Header{}
	if d.cfg.AuthToken != "" {
		headers.Set("Authorization", "Bearer "+d.cfg.AuthToken)
	}
	conn, resp, err := websocket.DefaultDialer.DialContext(ctx, d.cfg.ServerURL, headers)
	if err != nil {
		if resp != nil && resp.StatusCode == http.StatusUnauthorized {
			return false, errors.New("the server rejected the auth token (set it with `agentsync init --token`)")
		}
		if resp != nil && resp.StatusCode == http.StatusTooManyRequests {
			return false, errors.New("the server refuses more connections from your network's address")
		}
		if resp != nil {
			return false, fmt.Errorf("%w (HTTP %d)", err, resp.StatusCode)
		}
		return false, err
	}
	defer conn.Close()
	conn.SetReadLimit(maxServerMessage)
	alive := func() { _ = conn.SetReadDeadline(time.Now().Add(readTimeout)) }
	alive()
	conn.SetPingHandler(func(data string) error {
		alive()
		_ = conn.WriteControl(websocket.PongMessage, []byte(data), time.Now().Add(writeTimeout))
		return nil
	})

	d.mu.Lock()
	d.wsConn, d.wsRoom = conn, d.cfg.WorkspaceID
	d.tick++
	host, _ := os.Hostname()
	reg := protocol.RegisterRequest{
		NodeID:      d.nodeID,
		WorkspaceID: d.cfg.WorkspaceID,
		GitBranch:   d.gitBranchName,
		Developer:   d.cfg.Developer,
		Agent:       d.cfg.Agent,
		Hostname:    host,
		AuthToken:   d.cfg.AuthToken,
		Epoch:       d.epoch,
		LastSeq:     d.lastSeq,
		Protocol:    protocol.SyncProtocol,
	}
	d.mu.Unlock()

	s := session{d: d, conn: conn, room: reg.WorkspaceID, fresh: reg.Epoch == ""}
	defer func() {
		d.mu.Lock()
		if d.wsConn == conn {
			d.wsConn = nil
		}
		if s.ready {
			d.offlineSince = time.Now()
		}
		d.ready = false
		for id, ch := range d.pending {
			close(ch)
			delete(d.pending, id)
		}
		d.mu.Unlock()
	}()

	if err := d.sendOn(conn, protocol.MsgRegister, newReqID(), reg); err != nil {
		return false, err
	}

	hbCtx, stop := context.WithCancel(ctx)
	defer stop()
	go func() {
		ticker := time.NewTicker(d.cfg.HeartbeatInterval)
		defer ticker.Stop()
		for {
			select {
			case <-hbCtx.Done():
				return
			case <-ticker.C:
				if d.isServerConnected() {
					_ = d.sendOn(conn, protocol.MsgHeartbeat, "", protocol.HeartbeatPayload{NodeID: d.nodeID, WorkspaceID: reg.WorkspaceID})
				}
			}
		}
	}()

	for {
		var env protocol.Envelope
		if err := conn.ReadJSON(&env); err != nil {
			if s.fatal != nil {
				err = s.fatal
			}
			return s.ready, err
		}
		alive()
		if err := s.handle(env); err != nil {
			return s.ready, err
		}
	}
}

var errSwitchingRooms = errors.New("switching to another branch's room")

// session is the state of one connection. It is used by the reading goroutine only.
type session struct {
	d      *Daemon
	conn   *websocket.Conn
	room   string
	fresh  bool // this process has never been in the room
	ack    *protocol.RegisterResponse
	replay []protocol.PatchRecord
	ready  bool
	fatal  error
}

func (s *session) handle(env protocol.Envelope) error {
	d := s.d
	if env.RequestID != "" {
		d.mu.Lock()
		ch, ok := d.pending[env.RequestID]
		delete(d.pending, env.RequestID)
		d.mu.Unlock()
		if ok {
			ch <- env
			return nil
		}
	}

	switch env.Type {
	case protocol.MsgRegisterAck:
		var ack protocol.RegisterResponse
		if err := env.DecodePayload(&ack); err != nil {
			return err
		}
		if ack.Epoch == "" {
			return errors.New("the server runs an older agentsync version; it must be upgraded to 1.5 or later")
		}
		s.ack = &ack

	case protocol.MsgSyncReady:
		var sync protocol.SyncReady
		if err := env.DecodePayload(&sync); err != nil {
			return err
		}
		if s.ack == nil {
			return errors.New("protocol error: sync_ready before register_ack")
		}
		return s.becomeReady(sync)

	case protocol.MsgPatchBroadcast:
		var patch protocol.PatchRecord
		if err := env.DecodePayload(&patch); err != nil {
			return err
		}
		if !s.ready {
			s.replay = append(s.replay, patch)
			return nil
		}
		if d.leftBranch() {
			return errSwitchingRooms
		}
		d.applyRemote(patch)
		s.sawSeq(patch.Seq)

	case protocol.MsgPatchAck:
		var ack protocol.PatchAck
		if err := env.DecodePayload(&ack); err != nil {
			return err
		}
		d.removeFromOutbox(ack.ID)
		s.sawSeq(ack.Seq)

	case protocol.MsgLockEvent:
		var ev protocol.LockEvent
		if err := env.DecodePayload(&ev); err != nil {
			return err
		}
		if ev.Action != "acquired" && ev.Lock.OwnerNodeID == d.nodeID {
			d.logger.Printf("[daemon] own lock on %s %s", ev.Lock.Key, ev.Action)
			d.dropOwnLocks(func(l protocol.SymbolLock) bool { return l.ID == ev.Lock.ID })
			return nil
		}
		d.mu.Lock()
		if ev.Action == "acquired" {
			d.localLocks[ev.Lock.Key] = ev.Lock
		} else if cur, ok := d.localLocks[ev.Lock.Key]; ok && cur.OwnerNodeID == ev.Lock.OwnerNodeID {
			delete(d.localLocks, ev.Lock.Key)
		}
		d.mu.Unlock()

	case protocol.MsgError:
		var ep protocol.ErrorPayload
		_ = env.DecodePayload(&ep)
		if !s.ready {
			s.fatal = fmt.Errorf("server refused the connection: %s (%s)", ep.Message, ep.Code)
			return s.fatal
		}
		// A change the server will never accept must not be retried forever.
		if d.removeFromOutbox(env.RequestID) {
			d.setError("server rejected a change [%s]: %s", ep.Code, ep.Message)
		} else {
			d.logger.Printf("[daemon] server error [%s]: %s", ep.Code, ep.Message)
		}
	}
	return nil
}

func (s *session) sawSeq(seq uint64) {
	s.d.mu.Lock()
	defer s.d.mu.Unlock()
	if s.d.cfg.WorkspaceID == s.room && seq > s.d.lastSeq {
		s.d.lastSeq = seq
	}
}

// becomeReady catches up with the room and then opens the gates for local changes.
func (s *session) becomeReady(sync protocol.SyncReady) error {
	d, ack := s.d, s.ack
	if d.workspaceID() != s.room || d.leftBranch() {
		return errSwitchingRooms
	}
	d.applyReplay(s.replay, s.fresh)
	replayed := len(s.replay)
	s.replay = nil

	var reacquire, stale []protocol.SymbolLock
	d.mu.Lock()
	d.lastErr = ""
	// A changed epoch alone (the server restarted) is no reason to worry somebody who was
	// connected until just before.
	restarted := d.epoch != "" && ack.Epoch != d.epoch
	if ack.HistoryGap && (!restarted || time.Since(d.offlineSince) > 2*time.Minute) {
		d.warning = "Some changes made while this machine was disconnected are no longer available from the server. Commit or stash your work and `git pull` to make sure you have everything."
	}
	if ack.Epoch != d.epoch {
		d.lastSeq = 0
	}
	d.epoch, d.lastSeq = ack.Epoch, max(sync.Seq, d.lastSeq)
	locks := make(map[string]protocol.SymbolLock)
	for key, l := range d.localLocks {
		if l.OwnerNodeID == d.nodeID {
			locks[key] = l
			reacquire = append(reacquire, l)
		}
	}
	for _, l := range ack.ActiveLocks {
		if l.OwnerNodeID != d.nodeID {
			locks[l.Key] = l
		} else if _, held := locks[l.Key]; !held {
			stale = append(stale, l)
		}
	}
	d.localLocks = locks
	d.knownPeers = make(map[string]protocol.ActiveAgent)
	for _, p := range ack.ActivePeers {
		d.knownPeers[p.NodeID] = p
	}
	d.mu.Unlock()

	// Resend what was not acknowledged. The server recognises patches it already has by ID.
	d.outMu.Lock()
	for _, p := range d.outbox {
		if err := d.sendOn(s.conn, protocol.MsgPatchBroadcast, p.ID, p); err != nil {
			d.outMu.Unlock()
			return err
		}
	}
	d.activity.joined(s.room, ack.Activity)
	d.mu.Lock()
	d.ready = d.wsConn == s.conn
	d.mu.Unlock()
	d.outMu.Unlock()
	s.ready = true

	d.logger.Printf("[daemon] connected (%s, %d teammates online, %d missed changes)", ack.WorkspaceID, max(0, ack.TotalPeers-1), replayed)
	go d.restoreLocks(reacquire, stale)
	// Find everything edited while offline.
	d.requestRescan()
	return nil
}

// restoreLocks brings the server's lock table in line with ours after a reconnect.
func (d *Daemon) restoreLocks(held, stale []protocol.SymbolLock) {
	ctx := context.Background()
	for _, l := range stale {
		_ = d.callServer(ctx, protocol.MsgForceUnlock, protocol.ForceUnlockRequest{FilePath: l.FilePath, SymbolName: l.SymbolName}, nil)
	}
	for _, l := range held {
		var resp protocol.AcquireLockResponse
		err := d.callServer(ctx, protocol.MsgAcquireLock, protocol.AcquireLockRequest{
			FilePath: l.FilePath, SymbolName: l.SymbolName, Intent: l.Intent,
			Developer: l.Developer, Agent: l.Agent, TTLSeconds: l.EstimatedSeconds,
		}, &resp)
		if err != nil {
			return // disconnected again; the next session repeats this
		}
		d.mu.Lock()
		_, still := d.localLocks[l.Key]
		if resp.Granted && still {
			d.localLocks[l.Key] = *resp.Lock
		}
		d.mu.Unlock()
		if !resp.Granted {
			d.setError("lost the lock on %s while offline: %s", l.Key, resp.Message)
			d.dropOwnLocks(func(o protocol.SymbolLock) bool { return o.Key == l.Key })
		}
	}
}

// expireLocks drops locks that are too old to still be valid, for when the server cannot
// tell us.
func (d *Daemon) expireLocks() {
	now := time.Now()
	d.dropOwnLocks(func(l protocol.SymbolLock) bool { return now.Sub(l.AcquiredAt) > maxLockAge+30*time.Second })
	if !d.isServerConnected() {
		d.mu.Lock()
		for k, l := range d.localLocks {
			if l.OwnerNodeID != d.nodeID && now.After(l.ExpiresAt) {
				delete(d.localLocks, k)
			}
		}
		d.mu.Unlock()
	}
}

// ---- sending ----

// publish hands a change over for delivery. It stays in the outbox until acknowledged.
func (d *Daemon) publish(patch protocol.PatchRecord) {
	meta := patch.WithoutCode()
	if bundle, err := d.openBundle(patch); err == nil {
		meta.Lines = countLines(bundle, patch.BaseHash)
	}
	d.mu.Lock()
	d.appendPatchLocked(meta)
	d.mu.Unlock()
	if d.cfg.ServerURL == "" {
		return
	}
	d.outMu.Lock()
	defer d.outMu.Unlock()
	d.outbox = append(d.outbox, patch)
	d.mu.RLock()
	conn, ready := d.wsConn, d.ready
	d.mu.RUnlock()
	if ready && conn != nil {
		_ = d.sendOn(conn, protocol.MsgPatchBroadcast, patch.ID, patch)
	}
}

func (d *Daemon) removeFromOutbox(id string) bool {
	d.outMu.Lock()
	defer d.outMu.Unlock()
	for i := range d.outbox {
		if d.outbox[i].ID == id {
			d.outbox = append(d.outbox[:i], d.outbox[i+1:]...)
			return true
		}
	}
	return false
}

func (d *Daemon) inFlight() int {
	d.outMu.Lock()
	defer d.outMu.Unlock()
	return len(d.outbox)
}

// pendingChanges counts changes that teammates do not have yet.
func (d *Daemon) pendingChanges() int {
	d.dirtyMu.Lock()
	n := len(d.dirty)
	d.dirtyMu.Unlock()
	return n + d.inFlight()
}

// callServer sends a request and decodes the reply into out, which may be nil.
func (d *Daemon) callServer(ctx context.Context, msgType protocol.MessageType, payload, out any) error {
	reqID := newReqID()
	ch := make(chan protocol.Envelope, 1)
	d.mu.Lock()
	conn := d.wsConn
	if !d.ready || conn == nil {
		d.mu.Unlock()
		return errors.New("central server not connected")
	}
	d.pending[reqID] = ch
	d.mu.Unlock()
	defer func() {
		d.mu.Lock()
		delete(d.pending, reqID)
		d.mu.Unlock()
	}()

	if err := d.sendOn(conn, msgType, reqID, payload); err != nil {
		return err
	}
	timeout := time.NewTimer(requestTimeout)
	defer timeout.Stop()
	select {
	case resp, ok := <-ch:
		if !ok {
			return errors.New("server connection closed during request")
		}
		if resp.Type == protocol.MsgError {
			var ep protocol.ErrorPayload
			_ = resp.DecodePayload(&ep)
			return fmt.Errorf("server error [%s]: %s", ep.Code, ep.Message)
		}
		if out == nil {
			return nil
		}
		return resp.DecodePayload(out)
	case <-ctx.Done():
		return ctx.Err()
	case <-timeout.C:
		return errors.New("server request timed out")
	}
}

func (d *Daemon) sendOn(conn *websocket.Conn, typ protocol.MessageType, reqID string, payload any) error {
	d.mu.Lock()
	d.tick++
	clock := protocol.VectorClock{d.nodeID: d.tick}
	room := d.cfg.WorkspaceID
	d.mu.Unlock()
	env, err := protocol.NewEnvelope(typ, reqID, room, d.nodeID, clock, payload)
	if err != nil {
		return err
	}
	d.wsWriteMu.Lock()
	defer d.wsWriteMu.Unlock()
	_ = conn.SetWriteDeadline(time.Now().Add(writeTimeout))
	return conn.WriteJSON(env)
}

// closeWS leaves the room deliberately; the server then releases our locks at once.
func (d *Daemon) closeWS() {
	d.mu.Lock()
	conn := d.wsConn
	d.wsConn, d.ready = nil, false
	d.mu.Unlock()
	if conn != nil {
		_ = conn.WriteControl(websocket.CloseMessage, websocket.FormatCloseMessage(websocket.CloseNormalClosure, ""), time.Now().Add(time.Second))
		_ = conn.Close()
	}
}

func (d *Daemon) ownsLockOnFile(normPath string) bool {
	d.mu.RLock()
	defer d.mu.RUnlock()
	for _, l := range d.localLocks {
		if l.OwnerNodeID == d.nodeID && strings.EqualFold(l.FilePath, normPath) {
			return true
		}
	}
	return false
}
