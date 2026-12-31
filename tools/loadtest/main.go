// Command loadtest connects many real WebSocket clients to an agentsync server and checks that
// every client receives every change of its room exactly once and in order.
//
//	agentsync server --listen 127.0.0.1:9900 &
//	go run ./tools/loadtest --server ws://127.0.0.1:9900/ws --clients 1000 --rooms 1
//
// Use it only against a server you run yourself.
package main

import (
	"crypto/rand"
	"encoding/hex"
	"flag"
	"fmt"
	mrand "math/rand/v2"
	"net/http"
	"os"
	"sort"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/gorilla/websocket"

	"github.com/Omeraydognn/AgentSync/internal/protocol"
)

var (
	serverURL = flag.String("server", "ws://127.0.0.1:8765/ws", "server to test")
	token     = flag.String("token", "", "auth token of the server")
	clients   = flag.Int("clients", 1000, "number of connections")
	rooms     = flag.Int("rooms", 1, "number of rooms the clients are spread over")
	rate      = flag.Float64("rate", 20, "changes per second, all rooms together")
	size      = flag.Int("size", 4096, "payload bytes per change")
	duration  = flag.Duration("duration", 30*time.Second, "how long to send changes")
	churn     = flag.Int("churn", 0, "clients per second whose connection is cut and resumed")

	received, sent, orderErrors, gaps, reconnects, unexpected atomic.Int64

	latMu     sync.Mutex
	latencies []time.Duration
)

type client struct {
	node, room string

	mu       sync.Mutex // guards conn and writes
	conn     *websocket.Conn
	cutting  bool
	epoch    string
	seq      atomic.Uint64
	unacked  map[string]protocol.PatchRecord
	ready    chan struct{} // closed after the first sync
	onceDone bool
}

func (c *client) write(typ protocol.MessageType, id string, payload any) error {
	env, err := protocol.NewEnvelope(typ, id, c.room, c.node, nil, payload)
	if err != nil {
		return err
	}
	_ = c.conn.SetWriteDeadline(time.Now().Add(15 * time.Second))
	return c.conn.WriteJSON(env)
}

func (c *client) connect() error {
	header := http.Header{}
	if *token != "" {
		header.Set("Authorization", "Bearer "+*token)
	}
	conn, _, err := websocket.DefaultDialer.Dial(*serverURL, header)
	if err != nil {
		return err
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	c.conn, c.cutting = conn, false
	return c.write(protocol.MsgRegister, "reg", protocol.RegisterRequest{
		NodeID: c.node, WorkspaceID: c.room, Developer: c.node, Agent: "loadtest",
		Epoch: c.epoch, LastSeq: c.seq.Load(), Protocol: protocol.SyncProtocol,
	})
}

func (c *client) advance(seq uint64) {
	if last := c.seq.Load(); seq != last+1 {
		orderErrors.Add(1)
	}
	c.seq.Store(seq)
}

func (c *client) run(stop *atomic.Bool) {
	for !stop.Load() {
		if err := c.connect(); err != nil {
			unexpected.Add(1)
			time.Sleep(200 * time.Millisecond)
			continue
		}
		err := c.receive()
		c.mu.Lock()
		if !c.cutting && !stop.Load() {
			unexpected.Add(1)
			fmt.Fprintf(os.Stderr, "%s lost its connection: %v\n", c.node, err)
		}
		c.mu.Unlock()
		if !stop.Load() {
			reconnects.Add(1)
			time.Sleep(time.Duration(mrand.IntN(500)) * time.Millisecond)
		}
	}
}

func (c *client) receive() error {
	defer c.conn.Close()
	var local []time.Duration
	defer func() {
		latMu.Lock()
		latencies = append(latencies, local...)
		latMu.Unlock()
	}()
	syncing := true
	for {
		var env protocol.Envelope
		if err := c.conn.ReadJSON(&env); err != nil {
			return err
		}
		switch env.Type {
		case protocol.MsgRegisterAck:
			var ack protocol.RegisterResponse
			_ = env.DecodePayload(&ack)
			if ack.HistoryGap {
				gaps.Add(1)
			}
			c.epoch = ack.Epoch
		case protocol.MsgSyncReady:
			syncing = false
			c.mu.Lock()
			for id, p := range c.unacked {
				_ = c.write(protocol.MsgPatchBroadcast, id, p)
			}
			c.mu.Unlock()
			if !c.onceDone {
				c.onceDone = true
				close(c.ready)
			}
		case protocol.MsgPatchBroadcast:
			var p protocol.PatchRecord
			if err := env.DecodePayload(&p); err != nil {
				return err
			}
			c.advance(p.Seq)
			if p.OwnerNodeID == c.node {
				break // replayed: the acknowledgement was lost
			}
			received.Add(1)
			if at, err := strconv.ParseInt(p.Summary, 10, 64); err == nil && !syncing {
				local = append(local, time.Since(time.Unix(0, at)))
			}
		case protocol.MsgPatchAck:
			var ack protocol.PatchAck
			_ = env.DecodePayload(&ack)
			c.mu.Lock()
			delete(c.unacked, ack.ID)
			c.mu.Unlock()
			if ack.Seq > c.seq.Load() { // otherwise already seen in a replay
				c.advance(ack.Seq)
			}
		case protocol.MsgError:
			return fmt.Errorf("server error: %s", env.Payload)
		}
	}
}

func main() {
	flag.Parse()
	run := make([]byte, 4)
	_, _ = rand.Read(run)
	payload := strings.Repeat("x", *size)

	var stop atomic.Bool
	all := make([]*client, *clients)
	begin := time.Now()
	limit := make(chan struct{}, 100) // connections being opened at once
	for i := range all {
		c := &client{
			node: fmt.Sprintf("load-%d", i), room: fmt.Sprintf("loadtest-%s-%d", hex.EncodeToString(run), i%*rooms),
			unacked: make(map[string]protocol.PatchRecord), ready: make(chan struct{}),
		}
		all[i] = c
		limit <- struct{}{}
		go c.run(&stop)
		go func() { <-c.ready; <-limit }()
	}
	for _, c := range all {
		select {
		case <-c.ready:
		case <-time.After(30 * time.Second):
			fmt.Println("FAILED: not all clients could connect")
			os.Exit(1)
		}
	}
	fmt.Printf("connected       %d clients in %d room(s) in %s\n", *clients, *rooms, time.Since(begin).Round(time.Millisecond))

	members := make(map[string]int)
	perRoom := make(map[string]uint64)
	for _, c := range all {
		members[c.room]++
	}
	expected := int64(0)
	ticker := time.NewTicker(time.Duration(float64(time.Second) / *rate))
	cut := time.NewTicker(time.Second)
	end := time.After(*duration)
loop:
	for n := 0; ; {
		select {
		case <-end:
			break loop
		case <-cut.C:
			for i := 0; i < *churn; i++ {
				c := all[mrand.IntN(len(all))]
				c.mu.Lock()
				c.cutting = true
				_ = c.conn.NetConn().Close() // no goodbye, like a cable being pulled
				c.mu.Unlock()
			}
		case <-ticker.C:
			c := all[mrand.IntN(len(all))]
			id := fmt.Sprintf("%x-%d", run, n)
			n++
			p := protocol.PatchRecord{ID: id, FilePath: fmt.Sprintf("src/file%d.go", n%50), EncryptedPayload: payload, Summary: strconv.FormatInt(time.Now().UnixNano(), 10)}
			c.mu.Lock()
			c.unacked[id] = p
			_ = c.write(protocol.MsgPatchBroadcast, id, p) // resent after a reconnect if this fails
			c.mu.Unlock()
			sent.Add(1)
			perRoom[c.room]++
			expected += int64(members[c.room] - 1)
		}
	}
	ticker.Stop()
	cut.Stop()

	complete := func() bool {
		for _, c := range all {
			if c.seq.Load() != perRoom[c.room] {
				return false
			}
		}
		return true
	}
	for deadline := time.Now().Add(20 * time.Second); !complete() && time.Now().Before(deadline); {
		time.Sleep(50 * time.Millisecond)
	}
	done := complete()
	stop.Store(true)
	for _, c := range all {
		c.mu.Lock()
		_ = c.conn.Close()
		c.mu.Unlock()
	}
	time.Sleep(300 * time.Millisecond)

	latMu.Lock()
	sort.Slice(latencies, func(i, j int) bool { return latencies[i] < latencies[j] })
	at := func(q float64) time.Duration {
		if len(latencies) == 0 {
			return 0
		}
		return latencies[int(q*float64(len(latencies)-1))].Round(10 * time.Microsecond)
	}
	fmt.Printf("sent            %d changes of %d bytes in %s\n", sent.Load(), *size, *duration)
	fmt.Printf("delivered       %d of %d\n", received.Load(), expected)
	fmt.Printf("latency         p50 %s   p95 %s   p99 %s   max %s\n", at(.5), at(.95), at(.99), at(1))
	fmt.Printf("reconnects      %d (cut on purpose), %d unexpected\n", reconnects.Load(), unexpected.Load())
	fmt.Printf("order errors    %d, history gaps %d\n", orderErrors.Load(), gaps.Load())
	latMu.Unlock()
	if !done || received.Load() != expected || orderErrors.Load() != 0 || unexpected.Load() != 0 || gaps.Load() != 0 {
		fmt.Println("RESULT          FAILED")
		os.Exit(1)
	}
	fmt.Println("RESULT          OK")
}
