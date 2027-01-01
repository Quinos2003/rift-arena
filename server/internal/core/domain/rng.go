package domain

import "math"

// RNG is a small deterministic PCG-style generator. The simulation never uses
// math/rand so a replay seeded the same way produces the same sequence on
// every platform and Go version.
type RNG struct{ state uint64 }

// NewRNG seeds a generator.
func NewRNG(seed uint64) *RNG { return &RNG{state: seed*6364136223846793005 + 1442695040888963407} }

// Uint32 returns the next value.
func (r *RNG) Uint32() uint32 {
	old := r.state
	r.state = old*6364136223846793005 + 1442695040888963407
	xorshifted := uint32(((old >> 18) ^ old) >> 27)
	rot := uint32(old >> 59)
	return (xorshifted >> rot) | (xorshifted << ((-rot) & 31))
}

// Intn returns a value in [0, n), or 0 when n <= 0 (so a caller's empty
// range does not panic the sim). Bounds above MaxUint32 are treated as
// MaxUint32 (a uint32 source cannot cover more, and 1<<32 would wrap to a
// zero divisor). It always advances the generator once, keeping the
// sequence independent of the bound.
func (r *RNG) Intn(n int) int {
	v := r.Uint32()
	if n <= 0 {
		return 0
	}
	if uint64(n) > math.MaxUint32 {
		n = math.MaxUint32
	}
	return int(v % uint32(n))
}
