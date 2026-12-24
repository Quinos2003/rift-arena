package wire

import (
	"bytes"
	"errors"
	"testing"

	"github.com/Quinos2003/rift-arena/server/internal/core/domain"
)

func TestReplayStreamRoundTrip(t *testing.T) {
	welcome := EncodeWelcome(Welcome{TickRate: 60, SnapRate: 30, Arena: domain.OpenArena(),
		Roster: []domain.RosterEntry{{ID: 1, Team: 0, Name: "a"}}})
	frames := [][]byte{{1, 2, 3}, {}, bytes.Repeat([]byte{9}, 300)}
	got, err := DecodeReplayStream(EncodeReplayStream(welcome, 2, frames))
	if err != nil || got.FrameEvery != 2 || len(got.Frames) != 3 || got.Welcome.Arena.ID != "open" {
		t.Fatalf("got %+v err %v", got, err)
	}
	for i := range frames {
		if !bytes.Equal(got.Frames[i], frames[i]) {
			t.Fatalf("frame %d differs", i)
		}
	}
}

func TestReplayStreamRejectsBadInput(t *testing.T) {
	welcome := EncodeWelcome(Welcome{Arena: domain.OpenArena()})
	if _, err := DecodeReplayStream([]byte("RIFTRPL9xx")); !errors.Is(err, ErrNotReplay) {
		t.Fatalf("wrong magic: %v", err)
	}
	big := EncodeReplayStream(welcome, 2, [][]byte{make([]byte, MaxReplayFrameBytes+1)})
	if _, err := DecodeReplayStream(big); err == nil {
		t.Fatal("oversized frame accepted")
	}
	w := Writer{B: append([]byte(nil), ReplayMagic...)}
	w.Blob(welcome)
	w.U8(2)
	w.Uv(MaxReplayFrames + 1)
	if _, err := DecodeReplayStream(w.B); err == nil {
		t.Fatal("frame count over the cap accepted")
	}
	full := EncodeReplayStream(welcome, 2, [][]byte{{1}, {2}})
	for cut := len(ReplayMagic); cut < len(full); cut++ {
		if _, err := DecodeReplayStream(full[:cut]); err == nil {
			t.Fatalf("truncated stream (%d of %d bytes) accepted", cut, len(full))
		}
	}
}
