package wire

import (
	"bytes"
	"encoding/hex"
	"encoding/json"
	"flag"
	"os"
	"path/filepath"
	"testing"

	"github.com/Quinos2003/rift-arena/server/internal/core/domain"
)

var update = flag.Bool("update", false, "rewrite golden files in testdata")

// wireGolden is consumed by client/src/protocol.test.ts so the TypeScript
// codec is checked against bytes produced by the Go codec.
type wireGolden struct {
	Base     *domain.Snapshot `json:"base"`
	FullHex  string           `json:"fullHex"`
	Cur      *domain.Snapshot `json:"cur"`
	DeltaHex string           `json:"deltaHex"`
	LastSeq  uint32           `json:"lastSeq"`
	Events   []goldenEvent    `json:"events"`
	Input    InputMsg         `json:"input"`
	InputHex string           `json:"inputHex"`
	HelloHex string           `json:"helloHex"`
	Hello    Hello            `json:"hello"`
	Welcome  string           `json:"welcomeHex"`
	Reject   Reject           `json:"reject"`
	RejHex   string           `json:"rejectHex"`
	Account  Account          `json:"account"`
	AccHex   string           `json:"accountHex"`
	MatchEnd MatchEnd         `json:"matchEnd"`
	MatchHex string           `json:"matchEndHex"`
	Spectate Spectate         `json:"spectate"`
	SpecHex  string           `json:"spectateHex"`
	// Replay stream: the welcome above, then base as a full frame and cur
	// (with events) as a delta against it.
	ReplayHex string `json:"replayHex"`
}

type goldenEvent struct {
	Kind uint8      `json:"kind"`
	A    uint16     `json:"a"`
	B    uint16     `json:"b"`
	From domain.Vec `json:"from"`
	To   domain.Vec `json:"to"`
}

func buildWireGolden() wireGolden {
	rng := domain.NewRNG(11)
	base := randomSnap(rng, 40, []uint16{1, 2, 3, 4})
	cur := mutate(rng, base, 42)
	cur.Entities = append(cur.Entities[1:], domain.EntityState{ID: 9, Team: 1, X: 100, Y: 200, Aim: 3, HP: 100, Flags: 1})
	events := []domain.Event{
		{Kind: domain.EvShot, A: 2, B: 3, From: domain.Vec{X: 10, Y: 20}, To: domain.Vec{X: -5, Y: 9000}},
		{Kind: domain.EvKill, A: 2, B: 3},
	}
	var gev []goldenEvent
	for _, e := range events {
		gev = append(gev, goldenEvent{e.Kind, e.A, e.B, e.From, e.To})
	}
	in := InputMsg{AckTick: 42, Inputs: []domain.Input{
		{Seq: 7, Buttons: domain.BtnUp | domain.BtnFire, Aim: 65535, ViewTick: 38, ViewFrac: 128},
		{Seq: 8, Buttons: domain.BtnRight, Aim: 12, ViewTick: 39, ViewFrac: 0},
	}}
	hello := Hello{Version: Version, Name: "kite", AccountID: "a_0123456789abcdef01", Secret: "00ff"}
	rej := Reject{Code: RejectRateLimited, RetryAfter: 1200}
	acc := Account{AccountID: "a_0123456789abcdef01", Secret: "ab12", Rating: 1523, RD: 201, Games: 4}
	spec := Spectate{Version: Version, MatchID: "m1700000000-3"}
	me := MatchEnd{Winner: 1, Score: [2]uint16{12, 50}, RatingBefore: 1500, RatingAfter: 1471, RD: 290}
	welcome := Welcome{PlayerID: 2, Team: 1, Tick: 0, TickRate: 60, SnapRate: 30, Arena: domain.DefaultArena(),
		Roster: []domain.RosterEntry{{ID: 1, Team: 0, Name: "a"}, {ID: 2, Team: 1, Name: "b"}}, NextSeq: 77}
	return wireGolden{
		Base: base, FullHex: hex.EncodeToString(EncodeSnapshot(SnapshotMsg{Snap: base}, nil)),
		Cur: cur, DeltaHex: hex.EncodeToString(EncodeSnapshot(SnapshotMsg{LastInputSeq: 8, Snap: cur, Events: events}, base)),
		LastSeq: 8, Events: gev,
		Input: in, InputHex: hex.EncodeToString(EncodeInput(in)),
		Hello: hello, HelloHex: hex.EncodeToString(EncodeHello(hello)),
		Welcome: hex.EncodeToString(EncodeWelcome(welcome)),
		Reject:  rej, RejHex: hex.EncodeToString(EncodeReject(rej)),
		Account: acc, AccHex: hex.EncodeToString(EncodeAccount(acc)),
		MatchEnd: me, MatchHex: hex.EncodeToString(EncodeMatchEnd(me)),
		Spectate: spec, SpecHex: hex.EncodeToString(EncodeSpectate(spec)),
		ReplayHex: hex.EncodeToString(EncodeReplayStream(EncodeWelcome(welcome), 2, [][]byte{
			EncodeSnapshot(SnapshotMsg{Snap: base}, nil),
			EncodeSnapshot(SnapshotMsg{Snap: cur, Events: events}, base),
		})),
	}
}

func TestWireGolden(t *testing.T) {
	path := filepath.Join("testdata", "wire_golden.json")
	b, err := json.MarshalIndent(buildWireGolden(), "", " ")
	if err != nil {
		t.Fatal(err)
	}
	if *update {
		if err := os.WriteFile(path, b, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	stored, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read golden (run with -update to create): %v", err)
	}
	if !bytes.Equal(stored, b) {
		t.Fatal("wire format changed; bump Version, update client/src/protocol.ts, then run with -update")
	}
}
