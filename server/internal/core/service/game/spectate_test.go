package game

import (
	"testing"

	"github.com/Quinos2003/rift-arena/server/internal/core/domain"
	"github.com/Quinos2003/rift-arena/server/internal/core/domain/wire"
)

// specView splits a watcher's messages into decoded snapshots (against the
// watcher's own history) and the rest by type.
type specView struct {
	welcome *wire.Welcome
	snaps   []wire.SnapshotMsg
	have    map[uint32]*domain.Snapshot
	ends    int
	rejects []wire.Reject
}

func (v *specView) feed(t *testing.T, msgs [][]byte) {
	t.Helper()
	if v.have == nil {
		v.have = map[uint32]*domain.Snapshot{}
	}
	for _, b := range msgs {
		switch wire.Type(b) {
		case wire.MsgWelcome:
			w, err := wire.DecodeWelcome(b)
			if err != nil {
				t.Fatal(err)
			}
			v.welcome = &w
		case wire.MsgSnapshot:
			m, err := wire.DecodeSnapshot(b, func(tick uint32) *domain.Snapshot { return v.have[tick] })
			if err != nil {
				t.Fatal(err)
			}
			v.have[m.Snap.Tick] = m.Snap
			v.snaps = append(v.snaps, m)
		case wire.MsgMatchEnd:
			v.ends++
		case wire.MsgReject:
			rj, _ := wire.DecodeReject(b)
			v.rejects = append(v.rejects, rj)
		}
	}
}

func TestSpectatorSeesDelayedSnapshots(t *testing.T) {
	r, _, _ := newTestRoom(t)
	spec := newFakeConn()
	if !r.Spectate(spec) {
		t.Fatal("spectate refused")
	}
	delay := uint32(DefaultConfig().SpectatorDelay)
	var v specView
	for i := 0; i < int(delay)+60; i++ {
		r.Tick()
		v.feed(t, spec.take())
		for _, s := range v.snaps {
			if s.Snap.Tick+delay > r.World().Tick {
				t.Fatalf("frame for tick %d shown at tick %d (delay %d)", s.Snap.Tick, r.World().Tick, delay)
			}
		}
	}
	if v.welcome == nil || v.welcome.PlayerID != wire.SpectatorID || len(v.welcome.Roster) != 2 {
		t.Fatalf("welcome %+v", v.welcome)
	}
	if len(v.snaps) < 25 {
		t.Fatalf("only %d frames after the delay elapsed", len(v.snaps))
	}
	if got := v.snaps[len(v.snaps)-1].Snap.Tick; got+delay > r.World().Tick || got+delay+2 < r.World().Tick {
		t.Fatalf("newest frame %d at tick %d, want about %d behind", got, r.World().Tick, delay)
	}
}

func TestSpectatorAcksEnableDeltas(t *testing.T) {
	r, _, _ := newTestRoom(t)
	cfg := DefaultConfig()
	spec := newFakeConn()
	r.Spectate(spec)
	var v specView
	for i := 0; i < cfg.SpectatorDelay+10; i++ {
		r.Tick()
	}
	v.feed(t, spec.take())
	if len(v.snaps) == 0 || v.snaps[0].BaseTick != 0 {
		t.Fatalf("first frame should be full: %+v", v.snaps)
	}
	ack := v.snaps[len(v.snaps)-1].Snap.Tick
	// An ack beyond what was sent is ignored rather than trusted.
	spec.in <- wire.EncodeInput(wire.InputMsg{AckTick: r.World().Tick})
	r.Tick()
	r.Tick()
	v.snaps = nil
	v.feed(t, spec.take())
	for _, s := range v.snaps {
		if s.BaseTick != 0 {
			t.Fatalf("delta against an unsent tick: base %d", s.BaseTick)
		}
	}
	spec.in <- wire.EncodeInput(wire.InputMsg{AckTick: ack})
	r.Tick()
	r.Tick()
	v.snaps = nil
	v.feed(t, spec.take())
	if len(v.snaps) == 0 || v.snaps[len(v.snaps)-1].BaseTick != ack {
		t.Fatalf("want delta against %d, got %+v", ack, v.snaps)
	}
}

func TestSpectatorCannotSteer(t *testing.T) {
	r, _, _ := newTestRoom(t)
	spec := newFakeConn()
	r.Spectate(spec)
	r.Tick()
	twin, _, _ := newTestRoom(t)
	twin.Tick()
	for seq := uint32(1); seq <= 20; seq++ {
		spec.in <- wire.EncodeInput(wire.InputMsg{Inputs: []domain.Input{{Seq: seq, Buttons: domain.BtnUp | domain.BtnFire}}})
		r.Tick()
		twin.Tick()
	}
	if r.World().Hash() != twin.World().Hash() {
		t.Fatal("spectator input changed the world")
	}
	for _, id := range []uint16{1, 2} {
		if r.World().Player(id).LastSeq != 0 {
			t.Fatalf("player %d took a spectator input", id)
		}
	}
}

func TestSpectatorCapAndDisconnect(t *testing.T) {
	r, _, _ := newTestRoom(t)
	var conns []*fakeConn
	for i := 0; i < DefaultConfig().MaxSpectators+1; i++ {
		c := newFakeConn()
		conns = append(conns, c)
		r.Spectate(c)
	}
	r.Tick()
	if r.Spectators() != DefaultConfig().MaxSpectators {
		t.Fatalf("%d spectators attached", r.Spectators())
	}
	over := conns[len(conns)-1]
	var v specView
	v.feed(t, over.take())
	if !over.isClosed() || len(v.rejects) != 1 || v.rejects[0].Code != wire.RejectFull {
		t.Fatalf("spectator over the cap: closed %v rejects %+v", over.isClosed(), v.rejects)
	}
	close(conns[0].in)
	r.Tick()
	if r.Spectators() != DefaultConfig().MaxSpectators-1 {
		t.Fatalf("closed spectator still attached: %d", r.Spectators())
	}
}

func TestSpectatorsGetEndAndClose(t *testing.T) {
	r, _, _ := newTestRoom(t)
	spec := newFakeConn()
	r.Spectate(spec)
	for i := 0; i < 40; i++ {
		r.Tick()
	}
	r.Abandon()
	var v specView
	v.feed(t, spec.take())
	if v.ends == 0 || !spec.isClosed() {
		t.Fatalf("ends %d closed %v", v.ends, spec.isClosed())
	}
	// Frames still inside the delay window are flushed before the end.
	if len(v.snaps) == 0 || v.snaps[len(v.snaps)-1].Snap.Tick < 38 {
		t.Fatalf("pending frames not flushed: %d frames", len(v.snaps))
	}
	late := newFakeConn()
	if r.Spectate(late) {
		t.Fatal("spectate accepted after the match ended")
	}
}
