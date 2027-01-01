// Package domain holds the pure game model: fixed-point movement, collision,
// hitscan with rewind, snapshots, ratings and replay logs. It imports only the
// standard library and must stay deterministic.
package domain

// SubPx is the number of fixed-point sub-units per pixel. All positions are
// integers in sub-units so movement is bit-identical on server and client.
const SubPx = 16

// Simulation constants. Distances are in sub-units, times in ticks.
const (
	TickRate      = 60
	PlayerRadius  = 20 * SubPx
	MoveSpeed     = 4 * SubPx
	DiagSpeed     = MoveSpeed * 181 / 256 // ~ MoveSpeed / sqrt(2)
	MaxHP         = 100
	ShotDamage    = 20
	ShotRange     = 900 * SubPx
	FireCooldown  = 8
	RespawnTicks  = 3 * TickRate
	KillTarget    = 50
	MatchTicks    = 10 * 60 * TickRate
	HistoryTicks  = 64 // ring size, must exceed MaxRewindTick + 1
	MaxRewindTick = 30 // 500 ms
)

// HistoryTicks must exceed MaxRewindTick + 1; this fails to compile
// (constant underflow) if it does not.
const _ = uint(HistoryTicks - MaxRewindTick - 2)

// Input button bits.
const (
	BtnUp    uint8 = 1 << 0
	BtnDown  uint8 = 1 << 1
	BtnLeft  uint8 = 1 << 2
	BtnRight uint8 = 1 << 3
	BtnFire  uint8 = 1 << 4
)

// Team identifiers.
const (
	TeamA uint8 = 0
	TeamB uint8 = 1
)
