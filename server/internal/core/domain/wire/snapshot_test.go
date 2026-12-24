package wire

import (
	"errors"
	"reflect"
	"testing"

	"github.com/Quinos2003/rift-arena/server/internal/core/domain"
)

func randomSnap(rng *domain.RNG, tick uint32, ids []uint16) *domain.Snapshot {
	s := &domain.Snapshot{Tick: tick, Score: [2]uint16{uint16(rng.Intn(50)), uint16(rng.Intn(50))}, TicksLeft: uint32(rng.Intn(36000))}
	for _, id := range ids {
		s.Entities = append(s.Entities, domain.EntityState{
			ID: id, Team: uint8(id % 2), X: int32(rng.Intn(32000)), Y: int32(rng.Intn(19200)),
			Aim: uint16(rng.Uint32()), HP: uint8(rng.Intn(101)), Flags: uint8(rng.Intn(2)),
			Kills: uint16(rng.Intn(40)), Deaths: uint16(rng.Intn(40)),
		})
	}
	return s
}

// mutate copies base and changes a few fields, like one tick of play.
func mutate(rng *domain.RNG, base *domain.Snapshot, tick uint32) *domain.Snapshot {
	s := &domain.Snapshot{Tick: tick, Score: base.Score, TicksLeft: base.TicksLeft - 2}
	for _, e := range base.Entities {
		if rng.Intn(2) == 0 {
			e.X += int32(rng.Intn(129)) - 64
			e.Y += int32(rng.Intn(129)) - 64
		}
		if rng.Intn(3) == 0 {
			e.Aim += uint16(rng.Intn(500))
		}
		if rng.Intn(20) == 0 {
			e.HP -= 20
		}
		s.Entities = append(s.Entities, e)
	}
	return s
}

func TestSnapshotFullRoundTrip(t *testing.T) {
	rng := domain.NewRNG(1)
	s := randomSnap(rng, 10, []uint16{1, 2, 3, 4, 5, 6})
	msg := SnapshotMsg{LastInputSeq: 77, Snap: s, Events: []domain.Event{
		{Kind: domain.EvShot, A: 1, B: 2, From: domain.Vec{X: 1, Y: -2}, To: domain.Vec{X: 300, Y: 400}},
		{Kind: domain.EvKill, A: 1, B: 2},
	}}
	got, err := DecodeSnapshot(EncodeSnapshot(msg, nil), nil)
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(got.Snap, s) || got.LastInputSeq != 77 || !reflect.DeepEqual(got.Events, msg.Events) {
		t.Fatalf("round trip mismatch\n got %+v\nwant %+v", got, msg)
	}
}

func TestSnapshotDeltaRoundTrip(t *testing.T) {
	rng := domain.NewRNG(2)
	for trial := 0; trial < 200; trial++ {
		base := randomSnap(rng, uint32(100+trial), []uint16{1, 2, 3, 4, 5, 6, 7, 8})
		cur := mutate(rng, base, base.Tick+2)
		// entity churn: remove one, add one
		if trial%5 == 0 {
			cur.Entities = cur.Entities[1:]
			cur.Entities = append(cur.Entities, domain.EntityState{ID: 99, Team: 1, X: 5, Y: 6, HP: 100, Flags: 1})
		}
		enc := EncodeSnapshot(SnapshotMsg{Snap: cur}, base)
		lookup := func(tick uint32) *domain.Snapshot {
			if tick == base.Tick {
				return base
			}
			return nil
		}
		got, err := DecodeSnapshot(enc, lookup)
		if err != nil {
			t.Fatal(err)
		}
		if !reflect.DeepEqual(got.Snap, cur) {
			t.Fatalf("trial %d mismatch\n got %+v\nwant %+v", trial, got.Snap, cur)
		}
		if got.BaseTick != base.Tick {
			t.Fatalf("base tick %d", got.BaseTick)
		}
	}
}

func TestDeltaIsSmallerThanFull(t *testing.T) {
	rng := domain.NewRNG(3)
	ids := []uint16{1, 2, 3, 4, 5, 6, 7, 8, 9, 10, 11, 12, 13, 14, 15, 16}
	base := randomSnap(rng, 10, ids)
	cur := mutate(rng, base, 12)
	full := len(EncodeSnapshot(SnapshotMsg{Snap: cur}, nil))
	delta := len(EncodeSnapshot(SnapshotMsg{Snap: cur}, base))
	idle := len(EncodeSnapshot(SnapshotMsg{Snap: &domain.Snapshot{Tick: 14, Score: base.Score, TicksLeft: base.TicksLeft, Entities: base.Entities}}, base))
	t.Logf("16 players: full %d B, delta %d B, idle delta %d B", full, delta, idle)
	if delta >= full*2/3 {
		t.Fatalf("delta %d not meaningfully smaller than full %d", delta, full)
	}
	if idle > 24 {
		t.Fatalf("unchanged world should cost only the header, got %d", idle)
	}
}

func TestDeltaWithoutBaseFails(t *testing.T) {
	rng := domain.NewRNG(4)
	base := randomSnap(rng, 10, []uint16{1, 2})
	enc := EncodeSnapshot(SnapshotMsg{Snap: mutate(rng, base, 12)}, base)
	if _, err := DecodeSnapshot(enc, func(uint32) *domain.Snapshot { return nil }); !errors.Is(err, ErrMissingBase) {
		t.Fatalf("want ErrMissingBase, got %v", err)
	}
}

func TestTruncatedMessagesErrorWithoutPanic(t *testing.T) {
	rng := domain.NewRNG(5)
	enc := EncodeSnapshot(SnapshotMsg{Snap: randomSnap(rng, 3, []uint16{1, 2, 3})}, nil)
	for i := 0; i < len(enc); i++ {
		if _, err := DecodeSnapshot(enc[:i], nil); err == nil {
			t.Fatalf("truncated at %d decoded without error", i)
		}
	}
	in := EncodeInput(InputMsg{AckTick: 1, Inputs: []domain.Input{{Seq: 1}, {Seq: 2}}})
	for i := 0; i < len(in); i++ {
		if _, err := DecodeInput(in[:i]); err == nil {
			t.Fatalf("truncated input at %d decoded without error", i)
		}
	}
}

func TestInputRoundTrip(t *testing.T) {
	m := InputMsg{AckTick: 1234, Inputs: []domain.Input{
		{Seq: 50, Buttons: domain.BtnUp | domain.BtnFire, Aim: 40000, ViewTick: 1200, ViewFrac: 77},
		{Seq: 51, Buttons: domain.BtnLeft, Aim: 1, ViewTick: 1201, ViewFrac: 0},
	}}
	got, err := DecodeInput(EncodeInput(m))
	if err != nil || !reflect.DeepEqual(got, m) {
		t.Fatalf("got %+v err %v", got, err)
	}
}

func TestWelcomeRoundTrip(t *testing.T) {
	m := Welcome{PlayerID: 3, Team: 1, Tick: 9, TickRate: 60, SnapRate: 30, Arena: domain.DefaultArena(),
		Roster: []domain.RosterEntry{{ID: 1, Team: 0, Name: "nova"}, {ID: 3, Team: 1, Name: "ember"}}, NextSeq: 41}
	got, err := DecodeWelcome(EncodeWelcome(m))
	if err != nil {
		t.Fatal(err)
	}
	m.Arena = &domain.Arena{ID: m.Arena.ID, Width: m.Arena.Width, Height: m.Arena.Height, Walls: m.Arena.Walls}
	if !reflect.DeepEqual(got, m) {
		t.Fatalf("got %+v", got)
	}
}

func TestSmallMessagesRoundTrip(t *testing.T) {
	h := Hello{Version: Version, Name: "kite", AccountID: "a_0123456789abcdef01", Secret: "s3"}
	if got, err := DecodeHello(EncodeHello(h)); err != nil || got != h {
		t.Fatalf("hello %+v %v", got, err)
	}
	rj := Reject{Code: RejectAuth, RetryAfter: 7}
	if got, err := DecodeReject(EncodeReject(rj)); err != nil || got != rj {
		t.Fatalf("reject %+v %v", got, err)
	}
	ac := Account{AccountID: "a_1", Secret: "ff", Rating: 1488, RD: 290, Games: 7}
	if got, err := DecodeAccount(EncodeAccount(ac)); err != nil || got != ac {
		t.Fatalf("account %+v %v", got, err)
	}
	sp := Spectate{Version: Version, MatchID: "m1-2"}
	if got, err := DecodeSpectate(EncodeSpectate(sp)); err != nil || got != sp {
		t.Fatalf("spectate %+v %v", got, err)
	}
	q := Queue{Waiting: 3, Needed: 6, Window: 150}
	if got, err := DecodeQueue(EncodeQueue(q)); err != nil || got != q {
		t.Fatalf("queue %+v %v", got, err)
	}
	e := MatchEnd{Winner: -1, Score: [2]uint16{4, 4}, RatingBefore: 1500, RatingAfter: 1488, RD: 300}
	if got, err := DecodeMatchEnd(EncodeMatchEnd(e)); err != nil || got != e {
		t.Fatalf("match end %+v %v", got, err)
	}
	if ts, err := DecodeTimestamp(EncodePing(42)); err != nil || ts != 42 {
		t.Fatalf("ping %d %v", ts, err)
	}
	if _, err := DecodeHello(EncodeQueue(q)); !errors.Is(err, ErrBadType) {
		t.Fatalf("want ErrBadType, got %v", err)
	}
}
