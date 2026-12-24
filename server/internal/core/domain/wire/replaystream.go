package wire

import (
	"bytes"
	"errors"
)

// A replay stream is what the replay viewer downloads: a Welcome for
// spectator id 0 (arena and roster), then the match as snapshot messages,
// each a delta against the frame before it. The client decodes it with the
// same code it uses for live snapshots.
//
//	"RIFTRPL1" | blob Welcome | u8 frameEvery | uv n | n x blob Snapshot

// ReplayMagic opens every replay stream; the trailing digit is its format.
var ReplayMagic = []byte("RIFTRPL1")

// Limits a decoder enforces. A 10 minute match at 30 frames/s is 18,000
// frames, and a 16 player frame is well under 2 KiB even when full.
const (
	MaxReplayFrames     = 40_000
	MaxReplayFrameBytes = 16 << 10
	maxWelcomeBytes     = 64 << 10
)

// ErrNotReplay is returned for input without the replay magic.
var ErrNotReplay = errors.New("wire: not a replay stream")

// ReplayStream is a decoded replay stream; frames are still encoded.
type ReplayStream struct {
	Welcome    Welcome
	FrameEvery uint8
	Frames     [][]byte
}

// EncodeReplayStream joins an encoded header and frames.
func EncodeReplayStream(welcome []byte, frameEvery uint8, frames [][]byte) []byte {
	w := Writer{B: append([]byte(nil), ReplayMagic...)}
	w.Blob(welcome)
	w.U8(frameEvery)
	w.Uv(uint64(len(frames)))
	for _, f := range frames {
		w.Blob(f)
	}
	return w.B
}

// DecodeReplayStream splits a stream into its header and frames.
func DecodeReplayStream(b []byte) (ReplayStream, error) {
	if !bytes.HasPrefix(b, ReplayMagic) {
		return ReplayStream{}, ErrNotReplay
	}
	r := Reader{B: b[len(ReplayMagic):]}
	wb := r.Blob(maxWelcomeBytes)
	every := r.U8()
	n := r.Uv()
	if r.Err != nil {
		return ReplayStream{}, r.Err
	}
	if n > MaxReplayFrames {
		return ReplayStream{}, errors.New("wire: too many replay frames")
	}
	welcome, err := DecodeWelcome(wb)
	if err != nil {
		return ReplayStream{}, err
	}
	s := ReplayStream{Welcome: welcome, FrameEvery: every}
	for i := uint64(0); i < n && r.Err == nil; i++ {
		s.Frames = append(s.Frames, r.Blob(MaxReplayFrameBytes))
	}
	return s, r.Err
}
