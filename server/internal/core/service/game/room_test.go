package game

import (
	"context"
	"sync"
	"testing"
	"time"

	"github.com/Quinos2003/rift-arena/server/internal/core/domain"
	"github.com/Quinos2003/rift-arena/server/internal/core/domain/wire"
	"github.com/Quinos2003/rift-arena/server/internal/core/ports"
)

// fakeConn is a minimal in-package Conn so core tests need no adapters.
type fakeConn struct {
	mu     sync.Mutex
	in     chan []byte
	sent   [][]byte
	closed bool
}

func newFakeConn() *fakeConn { return &fakeConn{in: make(chan []byte, 256)} }

func (f *fakeConn) ID() string          { return "fake" }
func (f *fakeConn) Recv() <-chan []byte { return f.in }
func (f *fakeConn) Close() error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.closed = true
	return nil
}

func (f *fakeConn) isClosed() bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.closed
}
func (f *fakeConn) Send(b []byte) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.sent = append(f.sent, b)
	return nil
}

func (f *fakeConn) take() [][]byte {
	f.mu.Lock()
	defer f.mu.Unlock()
	out := f.sent
	f.sent = nil
	return out
}

var _ ports.Conn = (*fakeConn)(nil)

func newTestRoom(t *testing.T) (*Room, *fakeConn, *fakeConn) {
	t.Helper()
	a, b := newFakeConn(), newFakeConn()
	r := NewRoom("m", domain.OpenArena(), []Seat{
		{ID: 1, Team: 0, Name: "a", Token: "ta", Conn: a},
		{ID: 2, Team: 1, Name: "b", Token: "tb", Conn: b},
	}, 9, DefaultConfig())
	return r, a, b
}

func TestWelcomeThenSnapshotsAt30Hz(t *testing.T) {
	r, a, _ := newTestRoom(t)
	msgs := a.take()
	if len(msgs) != 1 || wire.Type(msgs[0]) != wire.MsgWelcome {
		t.Fatalf("want one welcome, got %d msgs", len(msgs))
	}
	w, err := wire.DecodeWelcome(msgs[0])
	if err != nil || w.PlayerID != 1 || len(w.Roster) != 2 || w.SnapRate != 30 {
		t.Fatalf("welcome %+v %v", w, err)
	}
	for i := 0; i < 60; i++ {
		r.Tick()
	}
	snaps := 0
	for _, m := range a.take() {
		if wire.Type(m) == wire.MsgSnapshot {
			snaps++
		}
	}
	if snaps != 30 {
		t.Fatalf("want 30 snapshots per second, got %d", snaps)
	}
}

func TestSnapshotsDeltaAgainstAckedTick(t *testing.T) {
	r, a, _ := newTestRoom(t)
	a.take()
	r.Tick()
	r.Tick()
	first := a.take()[0]
	if wire.SnapshotBaseTick(first) != 0 {
		t.Fatal("first snapshot must be full")
	}
	a.in <- wire.EncodeInput(wire.InputMsg{AckTick: 2})
	r.Tick()
	r.Tick()
	if got := wire.SnapshotBaseTick(a.take()[0]); got != 2 {
		t.Fatalf("want delta against acked tick 2, got base %d", got)
	}
	// Acking a tick from the future is ignored.
	a.in <- wire.EncodeInput(wire.InputMsg{AckTick: 999})
	r.Tick()
	r.Tick()
	if got := wire.SnapshotBaseTick(a.take()[0]); got != 2 {
		t.Fatalf("future ack must be ignored, base %d", got)
	}
	// Too old a base falls back to a full snapshot.
	for i := 0; i < domain.HistoryTicks; i++ {
		r.Tick()
	}
	msgs := a.take()
	if got := wire.SnapshotBaseTick(msgs[len(msgs)-1]); got != 0 {
		t.Fatalf("stale ack should give full snapshot, base %d", got)
	}
}

func TestRedundantInputsAppliedExactlyOnce(t *testing.T) {
	r, a, _ := newTestRoom(t)
	start := r.World().Player(1).Pos
	mk := func(from, to uint32) []byte {
		var ins []domain.Input
		for s := from; s <= to; s++ {
			ins = append(ins, domain.Input{Seq: s, Buttons: domain.BtnDown})
		}
		return wire.EncodeInput(wire.InputMsg{Inputs: ins})
	}
	a.in <- mk(1, 3)
	a.in <- mk(1, 5) // resend with overlap
	a.in <- mk(4, 5)
	for i := 0; i < 10; i++ {
		r.Tick()
	}
	p := r.World().Player(1)
	if p.LastSeq != 5 || p.Pos.Y != start.Y+5*domain.MoveSpeed {
		t.Fatalf("want 5 steps applied once, lastSeq %d y %d", p.LastSeq, p.Pos.Y-start.Y)
	}
	if st := r.Stats(1); st.DupInputs != 5 || st.InputsApplied != 5 {
		t.Fatalf("stats %+v", st)
	}
}

func TestInputQueueIsCappedAndCatchesUp(t *testing.T) {
	r, a, _ := newTestRoom(t)
	var ins []domain.Input
	for s := uint32(1); s <= 40; s++ {
		ins = append(ins, domain.Input{Seq: s})
		if len(ins) == wire.MaxInputsPerPacket {
			a.in <- wire.EncodeInput(wire.InputMsg{Inputs: ins})
			ins = nil
		}
	}
	a.in <- wire.EncodeInput(wire.InputMsg{Inputs: ins})
	r.Tick()
	if st := r.Stats(1); st.DroppedInputs != 8 {
		t.Fatalf("want 8 dropped over cap, got %+v", st)
	}
	// 31 left after the first tick; catch-up drains 2 per tick above CatchUpAt.
	ticks := 1
	for r.World().Player(1).LastSeq < 32 {
		r.Tick()
		ticks++
	}
	if ticks >= 32 {
		t.Fatalf("catch-up should drain faster than one per tick, took %d", ticks)
	}
}

func TestPingIsAnswered(t *testing.T) {
	r, a, _ := newTestRoom(t)
	a.take()
	a.in <- wire.EncodePing(1234)
	r.Tick()
	for _, m := range a.take() {
		if wire.Type(m) == wire.MsgPong {
			if ts, _ := wire.DecodeTimestamp(m); ts == 1234 {
				return
			}
		}
	}
	t.Fatal("no pong")
}

type manualClock struct {
	mu   sync.Mutex
	now  time.Time
	c    chan time.Time
	stop chan struct{}
	once sync.Once
}

func (m *manualClock) Now() time.Time {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.now
}
func (m *manualClock) NewTicker(time.Duration) ports.Ticker { return m }
func (m *manualClock) C() <-chan time.Time                  { return m.c }
func (m *manualClock) Stop()                                { m.once.Do(func() { close(m.stop) }) }
func (m *manualClock) advance(d time.Duration) {
	m.mu.Lock()
	m.now = m.now.Add(d)
	now := m.now
	m.mu.Unlock()
	select {
	case m.c <- now: // Run consumed the tick
	case <-m.stop: // Run already returned
	}
}

type countProbe struct {
	mu           sync.Mutex
	ticks, sends int
	bytes        int
}

func (p *countProbe) ObserveTick(time.Duration) { p.mu.Lock(); p.ticks++; p.mu.Unlock() }
func (p *countProbe) ObserveSend(n int)         { p.mu.Lock(); p.sends++; p.bytes += n; p.mu.Unlock() }

func TestRunAbandonsWhenEveryoneLeaves(t *testing.T) {
	r, a, b := newTestRoom(t)
	r.cfg.ReconnectGrace = 0
	probe := &countProbe{}
	r.SetProbe(probe)
	clk := &manualClock{now: time.Unix(0, 0), c: make(chan time.Time), stop: make(chan struct{})}
	done := make(chan Result, 1)
	go func() { done <- r.Run(context.Background(), clk) }()
	clk.advance(0) // Run has read its start time once this tick is consumed
	clk.advance(TickDuration * 3)
	close(a.in)
	close(b.in)
	clk.advance(TickDuration)
	res := <-done
	if !res.EndedEarly || res.Replay == nil || res.Replay.FinalTick < 3 {
		t.Fatalf("result %+v", res)
	}
	if probe.ticks != int(res.Replay.FinalTick) {
		t.Fatalf("probe saw %d ticks for %d", probe.ticks, res.Replay.FinalTick)
	}
}

func TestInputValidation(t *testing.T) {
	r, a, _ := newTestRoom(t)
	start := r.World().Player(1).Pos
	// A seq far in the future is rejected outright.
	a.in <- wire.EncodeInput(wire.InputMsg{Inputs: []domain.Input{{Seq: 1000, Buttons: domain.BtnDown}}})
	r.Tick()
	if p := r.World().Player(1); p.Pos != start || p.LastSeq != 0 || r.Stats(1).RejectedInputs != 1 {
		t.Fatalf("far-future seq accepted: lastSeq %d stats %+v", p.LastSeq, r.Stats(1))
	}
	// Unknown button bits are cleared before the world and the replay see them.
	a.in <- wire.EncodeInput(wire.InputMsg{Inputs: []domain.Input{{Seq: 1, Buttons: 0x80 | domain.BtnDown}}})
	r.Tick()
	if p := r.World().Player(1); p.LastSeq != 1 || p.Pos.Y != start.Y+domain.MoveSpeed {
		t.Fatalf("valid input not applied: %+v", p)
	}
	rep := r.Result().Replay
	last := rep.Ticks[len(rep.Ticks)-1].Inputs[0].Inputs[0]
	if last.Buttons != domain.BtnDown {
		t.Fatalf("replay recorded raw buttons %08b", last.Buttons)
	}
}

func TestDrainIsBoundedPerTick(t *testing.T) {
	r, a, _ := newTestRoom(t)
	for i := 0; i < 20; i++ {
		a.in <- wire.EncodePing(uint32(i))
	}
	r.Tick()
	if left := len(a.in); left != 20-DefaultConfig().MaxMsgsPerTick {
		t.Fatalf("want %d messages left after one tick, got %d", 20-DefaultConfig().MaxMsgsPerTick, left)
	}
}

func TestRejoinResumesSeatAndSeq(t *testing.T) {
	r, a, _ := newTestRoom(t)
	a.take()
	a.in <- wire.EncodeInput(wire.InputMsg{AckTick: 0, Inputs: []domain.Input{{Seq: 1, Buttons: domain.BtnDown}, {Seq: 2, Buttons: domain.BtnDown}, {Seq: 3, Buttons: domain.BtnDown}}})
	for i := 0; i < 4; i++ {
		r.Tick()
	}
	a.in <- wire.EncodeInput(wire.InputMsg{AckTick: 4}) // the old socket had a delta baseline
	r.Tick()
	close(a.in) // the socket dies
	r.Tick()
	if r.anyConnectedSeat(1) {
		t.Fatal("seat should be disconnected")
	}
	a2 := newFakeConn()
	if !r.Rejoin("ta", a2) {
		t.Fatal("rejoin refused")
	}
	r.Tick()
	r.Tick()
	msgs := a2.take()
	w, err := wire.DecodeWelcome(msgs[0])
	if err != nil || w.PlayerID != 1 || w.NextSeq != 4 || w.Tick == 0 {
		t.Fatalf("rejoin welcome %+v %v", w, err)
	}
	var sawFull bool
	for _, m := range msgs[1:] {
		if wire.Type(m) == wire.MsgSnapshot && wire.SnapshotBaseTick(m) == 0 {
			sawFull = true
		}
	}
	if !sawFull {
		t.Fatal("a rejoined client has no baseline and must get a full snapshot")
	}
	y := r.World().Player(1).Pos.Y
	a2.in <- wire.EncodeInput(wire.InputMsg{Inputs: []domain.Input{{Seq: 4, Buttons: domain.BtnDown}}})
	r.Tick()
	if p := r.World().Player(1); p.LastSeq != 4 || p.Pos.Y != y+domain.MoveSpeed {
		t.Fatalf("input after rejoin not applied: %+v", p)
	}
	if res := r.Result(); res.Players[0].Left || r.Stats(1).Rejoins != 1 {
		t.Fatalf("result %+v stats %+v", res.Players[0], r.Stats(1))
	}
}

func TestRejoinWithUnknownTokenIsClosed(t *testing.T) {
	r, _, _ := newTestRoom(t)
	stranger := newFakeConn()
	closed := false
	sc := &closeSpy{fakeConn: stranger, closed: &closed}
	r.Rejoin("nobody", sc)
	r.Tick()
	if !closed {
		t.Fatal("stranger's connection should be closed")
	}
}

type closeSpy struct {
	*fakeConn
	closed *bool
}

func (c *closeSpy) Close() error { *c.closed = true; return nil }

func TestLeaverIsMarkedInResult(t *testing.T) {
	r, _, b := newTestRoom(t)
	close(b.in)
	r.Tick()
	r.Abandon()
	res := r.Result()
	if res.Players[0].Left || !res.Players[1].Left {
		t.Fatalf("left flags %+v", res.Players)
	}
}

func TestRunWaitsReconnectGraceBeforeAbandoning(t *testing.T) {
	r, a, b := newTestRoom(t)
	r.cfg.ReconnectGrace = 30
	clk := &manualClock{now: time.Unix(0, 0), c: make(chan time.Time), stop: make(chan struct{})}
	done := make(chan Result, 1)
	go func() { done <- r.Run(context.Background(), clk) }()
	clk.advance(0)
	close(a.in)
	close(b.in)
	for i := 0; i < 6; i++ { // 24 ticks: still inside the grace
		clk.advance(4 * TickDuration)
	}
	select {
	case <-done:
		t.Fatal("abandoned before the reconnect grace elapsed")
	default:
	}
	for i := 0; i < 10; i++ {
		clk.advance(4 * TickDuration)
	}
	res := <-done
	if !res.EndedEarly {
		t.Fatalf("want abandon after grace, got %+v", res)
	}
}

func TestWelcomeRepeatsUntilClientSpeaks(t *testing.T) {
	r, a, _ := newTestRoom(t)
	a.take()
	count := func() int {
		n := 0
		for _, m := range a.take() {
			if wire.Type(m) == wire.MsgWelcome {
				n++
			}
		}
		return n
	}
	for i := 0; i < 2*welcomeResendTicks; i++ {
		r.Tick()
	}
	if n := count(); n != 2 {
		t.Fatalf("want 2 repeated welcomes, got %d", n)
	}
	a.in <- wire.EncodePing(1)
	for i := 0; i < 3*welcomeResendTicks; i++ {
		r.Tick()
	}
	if n := count(); n != 0 {
		t.Fatalf("welcome repeated after the client spoke: %d", n)
	}
}

func TestProbeCountsSnapshotBytes(t *testing.T) {
	r, a, b := newTestRoom(t)
	probe := &countProbe{}
	r.SetProbe(probe)
	a.take()
	b.take()
	for i := 0; i < 4; i++ {
		r.Tick()
	}
	want := 0
	for _, m := range append(a.take(), b.take()...) {
		if wire.Type(m) == wire.MsgSnapshot {
			want += len(m)
		}
	}
	if probe.sends != 4 || probe.bytes != want {
		t.Fatalf("probe %d sends %d bytes, want 4 sends %d bytes", probe.sends, probe.bytes, want)
	}
}
