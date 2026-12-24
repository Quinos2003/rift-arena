package wire

import (
	"errors"
	"fmt"

	"github.com/Quinos2003/rift-arena/server/internal/core/domain"
)

// Version is bumped on any incompatible change to the wire format.
const Version = 5

// Message types (first byte of every message).
const (
	MsgHello    uint8 = 0x01
	MsgWelcome  uint8 = 0x02
	MsgInput    uint8 = 0x03
	MsgSnapshot uint8 = 0x04
	MsgQueue    uint8 = 0x05
	MsgMatchEnd uint8 = 0x06
	MsgPing     uint8 = 0x07
	MsgPong     uint8 = 0x08
	MsgAccount  uint8 = 0x09
	MsgReject   uint8 = 0x0A
	MsgSpectate uint8 = 0x0B
)

// Reject codes. The client maps each to a fixed message; the server never
// sends internal error text.
const (
	RejectVersion     uint8 = 1 // protocol version mismatch
	RejectAuth        uint8 = 2 // unknown account or wrong secret
	RejectRateLimited uint8 = 3 // too many registrations from this address
	RejectFull        uint8 = 4 // account or connection capacity reached
	RejectInternal    uint8 = 5 // server-side failure
	RejectLocked      uint8 = 6 // matchmaking lockout after leaving matches early
	RejectNoMatch     uint8 = 7 // spectate: no such live match
)

// SpectatorID is the Welcome player id of a spectator; real players start at 1.
const SpectatorID uint16 = 0

// MaxInputsPerPacket bounds the redundant input window a client may send.
const MaxInputsPerPacket = 32

// ErrBadType is returned when decoding a message of an unexpected type.
var ErrBadType = errors.New("wire: unexpected message type")

// Type returns the message type byte, or 0 for an empty message.
func Type(b []byte) uint8 {
	if len(b) == 0 {
		return 0
	}
	return b[0]
}

func expect(r *Reader, t uint8) error {
	if got := r.U8(); got != t {
		if r.Err != nil {
			return r.Err
		}
		return fmt.Errorf("%w: got 0x%02x want 0x%02x", ErrBadType, got, t)
	}
	return nil
}

// Hello is the first client message. An empty AccountID asks the server to
// register a new account; otherwise Secret authenticates it.
type Hello struct {
	Version   uint8
	Name      string
	AccountID string
	Secret    string
}

func EncodeHello(m Hello) []byte {
	w := Writer{}
	w.U8(MsgHello)
	w.U8(m.Version)
	w.Str(m.Name)
	w.Str(m.AccountID)
	w.Str(m.Secret)
	return w.B
}

func DecodeHello(b []byte) (Hello, error) {
	r := Reader{B: b}
	if err := expect(&r, MsgHello); err != nil {
		return Hello{}, err
	}
	m := Hello{Version: r.U8(), Name: r.Str(32), AccountID: r.Str(32), Secret: r.Str(64)}
	return m, r.Err
}

// Spectate asks to watch a live match instead of playing. An empty MatchID
// picks any live match. It replaces Hello as the first message.
type Spectate struct {
	Version uint8
	MatchID string
}

func EncodeSpectate(m Spectate) []byte {
	w := Writer{}
	w.U8(MsgSpectate)
	w.U8(m.Version)
	w.Str(m.MatchID)
	return w.B
}

func DecodeSpectate(b []byte) (Spectate, error) {
	r := Reader{B: b}
	if err := expect(&r, MsgSpectate); err != nil {
		return Spectate{}, err
	}
	m := Spectate{Version: r.U8(), MatchID: r.Str(32)}
	return m, r.Err
}

// Account tells a client who it is. Secret is set only right after
// registration; the client must store it, the server keeps only a hash.
type Account struct {
	AccountID string
	Secret    string
	Rating    int32
	RD        uint16
	Games     uint32
}

func EncodeAccount(m Account) []byte {
	w := Writer{}
	w.U8(MsgAccount)
	w.Str(m.AccountID)
	w.Str(m.Secret)
	w.Zz(int64(m.Rating))
	w.U16(m.RD)
	w.Uv(uint64(m.Games))
	return w.B
}

func DecodeAccount(b []byte) (Account, error) {
	r := Reader{B: b}
	if err := expect(&r, MsgAccount); err != nil {
		return Account{}, err
	}
	m := Account{AccountID: r.Str(32), Secret: r.Str(64), Rating: int32(r.Zz()), RD: r.U16(), Games: uint32(r.Uv())}
	return m, r.Err
}

// Reject tells the client why the server is about to close the connection.
type Reject struct {
	Code       uint8
	RetryAfter uint32 // seconds, 0 if not applicable
}

func EncodeReject(m Reject) []byte {
	w := Writer{}
	w.U8(MsgReject)
	w.U8(m.Code)
	w.U32(m.RetryAfter)
	return w.B
}

func DecodeReject(b []byte) (Reject, error) {
	r := Reader{B: b}
	if err := expect(&r, MsgReject); err != nil {
		return Reject{}, err
	}
	m := Reject{Code: r.U8(), RetryAfter: r.U32()}
	return m, r.Err
}

// Welcome starts a match for one client.
type Welcome struct {
	PlayerID uint16
	Team     uint8
	Tick     uint32
	TickRate uint8
	SnapRate uint8
	Arena    *domain.Arena
	Roster   []domain.RosterEntry
	// NextSeq is the input seq the client must continue from. It is 1 for
	// a new match and lastQueued+1 when rejoining a running one.
	NextSeq uint32
}

func EncodeWelcome(m Welcome) []byte {
	w := Writer{}
	w.U8(MsgWelcome)
	w.U16(m.PlayerID)
	w.U8(m.Team)
	w.U32(m.Tick)
	w.U8(m.TickRate)
	w.U8(m.SnapRate)
	a := m.Arena
	w.Str(a.ID)
	w.Uv(uint64(a.Width))
	w.Uv(uint64(a.Height))
	w.Uv(uint64(len(a.Walls)))
	for _, r := range a.Walls {
		w.Zz(int64(r.X))
		w.Zz(int64(r.Y))
		w.Zz(int64(r.W))
		w.Zz(int64(r.H))
	}
	w.Uv(uint64(len(m.Roster)))
	for _, e := range m.Roster {
		w.U16(e.ID)
		w.U8(e.Team)
		w.Str(e.Name)
	}
	w.U32(m.NextSeq)
	return w.B
}

func DecodeWelcome(b []byte) (Welcome, error) {
	r := Reader{B: b}
	if err := expect(&r, MsgWelcome); err != nil {
		return Welcome{}, err
	}
	m := Welcome{PlayerID: r.U16(), Team: r.U8(), Tick: r.U32(), TickRate: r.U8(), SnapRate: r.U8()}
	a := &domain.Arena{ID: r.Str(32), Width: int32(r.Uv()), Height: int32(r.Uv())}
	n := r.Uv()
	for i := uint64(0); i < n && r.Err == nil; i++ {
		a.Walls = append(a.Walls, domain.Rect{X: int32(r.Zz()), Y: int32(r.Zz()), W: int32(r.Zz()), H: int32(r.Zz())})
	}
	m.Arena = a
	n = r.Uv()
	for i := uint64(0); i < n && r.Err == nil; i++ {
		m.Roster = append(m.Roster, domain.RosterEntry{ID: r.U16(), Team: r.U8(), Name: r.Str(32)})
	}
	m.NextSeq = r.U32()
	return m, r.Err
}

// InputMsg carries every unacknowledged input; seqs are contiguous from
// Inputs[0].Seq. AckTick is the newest snapshot the client decoded.
type InputMsg struct {
	AckTick uint32
	Inputs  []domain.Input
}

func EncodeInput(m InputMsg) []byte {
	w := Writer{}
	w.U8(MsgInput)
	w.U32(m.AckTick)
	var first uint32
	if len(m.Inputs) > 0 {
		first = m.Inputs[0].Seq
	}
	w.U32(first)
	w.U8(uint8(len(m.Inputs)))
	for _, in := range m.Inputs {
		w.U8(in.Buttons)
		w.U16(in.Aim)
		w.U32(in.ViewTick)
		w.U8(in.ViewFrac)
	}
	return w.B
}

func DecodeInput(b []byte) (InputMsg, error) {
	r := Reader{B: b}
	if err := expect(&r, MsgInput); err != nil {
		return InputMsg{}, err
	}
	m := InputMsg{AckTick: r.U32()}
	first := r.U32()
	n := int(r.U8())
	if n > MaxInputsPerPacket {
		return InputMsg{}, fmt.Errorf("wire: %d inputs exceeds max %d", n, MaxInputsPerPacket)
	}
	for i := 0; i < n && r.Err == nil; i++ {
		m.Inputs = append(m.Inputs, domain.Input{
			Seq: first + uint32(i), Buttons: r.U8(), Aim: r.U16(), ViewTick: r.U32(), ViewFrac: r.U8(),
		})
	}
	return m, r.Err
}

// Queue reports matchmaking progress.
type Queue struct {
	Waiting uint16
	Needed  uint16
	Window  uint16
}

func EncodeQueue(m Queue) []byte {
	w := Writer{}
	w.U8(MsgQueue)
	w.U16(m.Waiting)
	w.U16(m.Needed)
	w.U16(m.Window)
	return w.B
}

func DecodeQueue(b []byte) (Queue, error) {
	r := Reader{B: b}
	if err := expect(&r, MsgQueue); err != nil {
		return Queue{}, err
	}
	m := Queue{Waiting: r.U16(), Needed: r.U16(), Window: r.U16()}
	return m, r.Err
}

// MatchEnd closes a match for one client with its rating change.
type MatchEnd struct {
	Winner       int8
	Score        [2]uint16
	RatingBefore int32
	RatingAfter  int32
	RD           uint16
}

func EncodeMatchEnd(m MatchEnd) []byte {
	w := Writer{}
	w.U8(MsgMatchEnd)
	w.U8(uint8(m.Winner))
	w.U16(m.Score[0])
	w.U16(m.Score[1])
	w.Zz(int64(m.RatingBefore))
	w.Zz(int64(m.RatingAfter))
	w.U16(m.RD)
	return w.B
}

func DecodeMatchEnd(b []byte) (MatchEnd, error) {
	r := Reader{B: b}
	if err := expect(&r, MsgMatchEnd); err != nil {
		return MatchEnd{}, err
	}
	m := MatchEnd{Winner: int8(r.U8()), Score: [2]uint16{r.U16(), r.U16()}}
	m.RatingBefore = int32(r.Zz())
	m.RatingAfter = int32(r.Zz())
	m.RD = r.U16()
	return m, r.Err
}

// EncodePing / EncodePong carry an opaque client timestamp in ms.
func EncodePing(t uint32) []byte { w := Writer{}; w.U8(MsgPing); w.U32(t); return w.B }
func EncodePong(t uint32) []byte { w := Writer{}; w.U8(MsgPong); w.U32(t); return w.B }

// DecodeTimestamp reads a Ping or Pong body.
func DecodeTimestamp(b []byte) (uint32, error) {
	r := Reader{B: b}
	r.U8()
	t := r.U32()
	return t, r.Err
}
