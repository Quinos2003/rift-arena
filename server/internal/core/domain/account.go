package domain

import "time"

// Account is a player identity. The client holds a server-issued secret;
// the server keeps only its SHA-256 so a leaked store cannot be replayed.
type Account struct {
	ID          string
	Name        string
	SecretHash  [32]byte
	Rating      Rating
	Games       int
	Wins        int
	Dodges      int       // matches left before the end
	LockedUntil time.Time // matchmaking lockout from the dodge penalty
	CreatedAt   time.Time
	// Version is the optimistic-concurrency token: stores only accept an
	// Update whose Version matches the stored row, then increment it.
	Version int64
}
