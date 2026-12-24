package integration

import (
	"testing"
	"time"

	"github.com/Quinos2003/rift-arena/server/internal/core/domain"
	"github.com/Quinos2003/rift-arena/server/internal/core/domain/wire"
)

func TestSpectateWithoutLiveMatchIsRejected(t *testing.T) {
	e := newMatchEnv(t, 600)
	for _, tc := range []struct {
		msg  []byte
		code uint8
	}{
		{wire.EncodeSpectate(wire.Spectate{Version: wire.Version}), wire.RejectNoMatch},
		{wire.EncodeSpectate(wire.Spectate{Version: wire.Version - 1}), wire.RejectVersion},
	} {
		c := e.ln.Dial()
		_ = c.Send(tc.msg)
		rj, err := wire.DecodeReject(e.waitFor(c, wire.MsgReject))
		if err != nil || rj.Code != tc.code {
			t.Fatalf("want reject %d, got %+v %v", tc.code, rj, err)
		}
	}
}

func TestSpectatorWatchesALiveMatchToTheEnd(t *testing.T) {
	e := newMatchEnv(t, 600)
	shooter, _ := e.startMatch()

	unknown := e.ln.Dial()
	_ = unknown.Send(wire.EncodeSpectate(wire.Spectate{Version: wire.Version, MatchID: "no-such-match"}))
	if rj, _ := wire.DecodeReject(e.waitFor(unknown, wire.MsgReject)); rj.Code != wire.RejectNoMatch {
		t.Fatalf("unknown match id: %+v", rj)
	}

	spec := e.ln.Dial()
	_ = spec.Send(wire.EncodeSpectate(wire.Spectate{Version: wire.Version}))
	w, err := wire.DecodeWelcome(e.waitFor(spec, wire.MsgWelcome))
	if err != nil || w.PlayerID != wire.SpectatorID || len(w.Roster) != 2 {
		t.Fatalf("spectator welcome %+v %v", w, err)
	}

	have := map[uint32]*domain.Snapshot{}
	frames, kills := 0, 0
	var end *wire.MatchEnd
	read := func() {
		for len(spec.Recv()) > 0 {
			b := <-spec.Recv()
			switch wire.Type(b) {
			case wire.MsgSnapshot:
				m, err := wire.DecodeSnapshot(b, func(t uint32) *domain.Snapshot { return have[t] })
				if err != nil {
					t.Fatal(err)
				}
				have[m.Snap.Tick] = m.Snap
				frames++
				for _, ev := range m.Events {
					if ev.Kind == domain.EvKill {
						kills++
					}
				}
				_ = spec.Send(wire.EncodeInput(wire.InputMsg{AckTick: m.Snap.Tick}))
			case wire.MsgMatchEnd:
				m, _ := wire.DecodeMatchEnd(b)
				end = &m
			}
		}
	}
	playerEnd := e.playUntilEnd(shooter, func(int) { read() })
	for i := 0; end == nil && i < 1000; i++ {
		e.clk.Advance(e.cfg.QueueTick)
		read()
	}
	if end == nil || end.Winner != playerEnd.Winner || end.Score != playerEnd.Score {
		t.Fatalf("spectator end %+v, players saw %+v", end, playerEnd)
	}
	if frames < 10 || kills == 0 {
		t.Fatalf("spectator saw %d frames and %d kills", frames, kills)
	}
	// Once the lobby has settled the match it is no longer offered.
	for deadline := time.Now().Add(5 * time.Second); ; {
		late := e.ln.Dial()
		_ = late.Send(wire.EncodeSpectate(wire.Spectate{Version: wire.Version}))
		rj, _ := wire.DecodeReject(e.waitFor(late, wire.MsgReject))
		if rj.Code == wire.RejectNoMatch {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("finished match still offered to spectators: %+v", rj)
		}
		time.Sleep(time.Millisecond)
	}
}
