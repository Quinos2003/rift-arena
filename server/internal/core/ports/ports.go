// Package ports declares the interfaces the core uses to reach the outside
// world. Adapters implement them; the core never imports an adapter.
package ports

import (
	"context"
	"errors"
	"time"

	"github.com/Quinos2003/rift-arena/server/internal/core/domain"
)

// ErrClosed is returned by Send on a closed connection.
var ErrClosed = errors.New("conn closed")

// Conn is a message-oriented, possibly unreliable and unordered channel to
// one client. WebSocket, WebTransport datagrams and UDP all fit behind it.
type Conn interface {
	// ID identifies the connection in logs.
	ID() string
	// Send queues a message without blocking. Implementations may drop it.
	Send(msg []byte) error
	// Recv yields inbound messages and is closed when the peer is gone.
	Recv() <-chan []byte
	// Close releases the connection.
	Close() error
}

// Transport accepts client connections.
type Transport interface {
	Accept(ctx context.Context) (Conn, error)
}

// ErrNotFound is returned by stores when a record does not exist.
var ErrNotFound = errors.New("not found")

// AccountStore persists accounts. Update replaces the stored record.
type AccountStore interface {
	Create(ctx context.Context, a domain.Account) error
	Get(ctx context.Context, id string) (domain.Account, bool, error)
	Update(ctx context.Context, a domain.Account) error
}

// Entropy is a source of cryptographically secure random bytes
// (crypto/rand.Reader in production, a fixed stream in tests).
type Entropy interface {
	Read(p []byte) (int, error)
}

// RatingStore persists Glicko-2 ratings keyed by player token.
type RatingStore interface {
	Get(ctx context.Context, token string) (domain.Rating, bool, error)
	Put(ctx context.Context, token string, r domain.Rating) error
}

// ReplayStore persists replays.
type ReplayStore interface {
	Save(ctx context.Context, r *domain.Replay) (string, error)
	Load(ctx context.Context, id string) (*domain.Replay, error)
}

// Ticker delivers ticks until stopped.
type Ticker interface {
	C() <-chan time.Time
	Stop()
}

// Clock abstracts wall time so services can be driven by tests.
type Clock interface {
	Now() time.Time
	NewTicker(d time.Duration) Ticker
}
