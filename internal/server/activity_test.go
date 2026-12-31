package server

import (
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/Omeraydognn/AgentSync/internal/protocol"
)

func TestActivityBoardReturnsOnlyNews(t *testing.T) {
	var b activityBoard
	t0 := time.Now()
	_ = b.set("ada", "A1", t0)
	_ = b.set("bob", "B1", t0)
	r := b.since(0, "bob", t0.Add(3*time.Second))
	if len(r.Nodes) != 1 || r.Nodes[0] != (protocol.NodeActivity{NodeID: "ada", Payload: "A1", AgeMS: 3000}) {
		t.Fatalf("got %+v", r)
	}
	if again := b.since(r.Revision, "bob", t0); len(again.Nodes) != 0 {
		t.Errorf("nothing changed, got %+v", again)
	}
	b.remove("ada")
	if gone := b.since(r.Revision, "bob", t0); len(gone.Nodes) != 1 || gone.Nodes[0].Payload != "" {
		t.Errorf("ada left, got %+v", gone)
	}
	if fresh := b.since(0, "bob", t0); len(fresh.Nodes) != 0 {
		t.Errorf("a newcomer does not need to hear about ada, got %+v", fresh)
	}
	if err := b.set("ada", strings.Repeat("x", protocol.MaxActivityBytes+1), t0); err == nil {
		t.Error("accepted an oversized message")
	}
}

func TestActivityBoardPagesThroughLargeRooms(t *testing.T) {
	var b activityBoard
	for i := range 1000 {
		_ = b.set(fmt.Sprint(i), "x", time.Now())
	}
	got := make(map[string]bool)
	for rev := uint64(0); ; {
		r := b.since(rev, "7", time.Now())
		for _, n := range r.Nodes {
			got[n.NodeID] = true
		}
		rev = r.Revision
		if len(r.Nodes) < protocol.MaxActivityNodes {
			break
		}
	}
	if len(got) != 999 {
		t.Errorf("got %d of 999 machines", len(got))
	}
	for i := range 1000 {
		b.remove(fmt.Sprint(i))
	}
	if len(b.nodes) > maxTombstones || b.left != len(b.nodes) {
		t.Errorf("%d entries are kept for machines that left, %d counted", len(b.nodes), b.left)
	}
	if r := b.since(500, "7", time.Now()); r.Forgotten <= 500 {
		t.Errorf("a reader that missed departures is not told: %+v", r.Forgotten)
	}
}

func TestAReplacedConnectionNoLongerSharesActivity(t *testing.T) {
	s := start(t, Config{})
	bob := join(t, s, "bob", nil)
	shared := func() int {
		var r protocol.ActivityResponse
		bob.send(protocol.MsgActivityReq, "q", protocol.ActivityRequest{})
		bob.until(protocol.MsgActivityResp, &r)
		return len(r.Nodes)
	}
	ada := join(t, s, "ada", nil)
	ada.send(protocol.MsgActivity, "", protocol.ActivityUpdate{Payload: "secret"})
	for i := 0; shared() != 1; i++ {
		if i > 100 {
			t.Fatal("activity did not arrive")
		}
		time.Sleep(10 * time.Millisecond)
	}
	// ada's connection died and sharing was switched off before the server noticed.
	join(t, s, "ada", nil)
	if n := shared(); n != 0 {
		t.Errorf("%d machines still seem to share", n)
	}
}
