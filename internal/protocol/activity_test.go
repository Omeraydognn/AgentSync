package protocol

import (
	"fmt"
	"strings"
	"testing"
)

func TestActivityIsBoundToRoomSenderAndKey(t *testing.T) {
	key, other := make([]byte, 32), append(make([]byte, 31), 1)
	enc, err := EncryptActivity(key, "room", "ada", ActivitySnapshot{Seq: 7, Agents: []AgentActivity{{ID: "x", State: AgentWorking}}})
	if err != nil {
		t.Fatal(err)
	}
	if got, err := DecryptActivity(key, "room", "ada", enc); err != nil || got.Seq != 7 || len(got.Agents) != 1 {
		t.Fatalf("got %+v, %v", got, err)
	}
	for name, f := range map[string]func() error{
		"other key":    func() error { _, err := DecryptActivity(other, "room", "ada", enc); return err },
		"other room":   func() error { _, err := DecryptActivity(key, "room2", "ada", enc); return err },
		"other sender": func() error { _, err := DecryptActivity(key, "room", "bob", enc); return err },
		"garbage":      func() error { _, err := DecryptActivity(key, "room", "ada", "AAAA"); return err },
		"used as code": func() error { _, err := DecryptPatchBundle(key, "v2:"+enc, activityAAD("room", "ada")); return err },
	} {
		if f() == nil {
			t.Errorf("%s: accepted", name)
		}
	}
}

func TestActivityAlwaysFitsAndKeepsTheNewestEvents(t *testing.T) {
	var snap ActivitySnapshot
	for i := range 20 {
		a := AgentActivity{ID: fmt.Sprint(i), Tool: "claude", State: AgentWorking}
		for j := range 20 {
			a.Events = append(a.Events, ActivityEvent{Action: ActionRead, File: fmt.Sprintf("%s/%d", strings.Repeat("d", 200), j)})
		}
		snap.Agents = append(snap.Agents, a)
	}
	key := make([]byte, 32)
	enc, err := EncryptActivity(key, "r", "n", snap)
	if err != nil {
		t.Fatal(err)
	}
	got, err := DecryptActivity(key, "r", "n", enc)
	if err != nil {
		t.Fatal(err)
	}
	ev := got.Agents[0].Events
	if len(enc) > MaxActivityBytes || len(ev) == 0 || !strings.HasSuffix(ev[len(ev)-1].File, "/19") {
		t.Errorf("%d bytes, events %+v", len(enc), ev)
	}
	if len(snap.Agents[0].Events) != 20 {
		t.Error("the caller's snapshot was changed")
	}
}

func TestHostileActivityIsCleaned(t *testing.T) {
	key := make([]byte, 32)
	enc, _ := EncryptActivity(key, "r", "n", ActivitySnapshot{Agents: []AgentActivity{{
		ID: strings.Repeat("x", 500), State: "<b>", AgeMS: -5,
		Events: []ActivityEvent{{Action: "explode", File: "../../etc/passwd", Added: -3, AgeMS: -1}, {Action: ActionRead, File: "ok.go"}},
	}}})
	got, err := DecryptActivity(key, "r", "n", enc)
	if err != nil {
		t.Fatal(err)
	}
	a := got.Agents[0]
	if len(a.ID) > 32 || a.State != AgentWaiting || a.AgeMS != 0 || a.Events[0] != (ActivityEvent{Action: ActionOther}) || a.Events[1].File != "ok.go" {
		t.Errorf("got %+v", a)
	}
}
