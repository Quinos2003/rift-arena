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

// ErrExists is returned when creating a record whose id is taken.
var ErrExists = errors.New("already exists")

// ErrConflict is returned by Update when the record changed since it was
// read (Version mismatch). Callers re-read and reapply.
var ErrConflict = errors.New("concurrent update")

// ErrRetryable wraps transient store failures (serialization failure,
// deadlock, lock timeout) that are safe to retry from a fresh read.
var ErrRetryable = errors.New("transient store failure")

// AccountStore persists accounts. Update writes a only if the stored
// Version equals a.Version, and bumps the stored Version.
type AccountStore interface {
	Create(ctx context.Context, a domain.Account) error
	Get(ctx context.Context, id string) (domain.Account, bool, error)
	Update(ctx context.Context, a domain.Account) error
	Count(ctx context.Context) (int, error)
}

// PeerAddressed is implemented by connections that know the peer's IP.
type PeerAddressed interface {
	RemoteAddr() string
}

// Entropy is a source of cryptographically secure random bytes
// (crypto/rand.Reader in production, a fixed stream in tests).
type Entropy interface {
	Read(p []byte) (int, error)
}

// ReplayStore persists replays.
type ReplayStore interface {
	Save(ctx context.Context, r *domain.Replay) (string, error)
	Load(ctx context.Context, id string) (*domain.Replay, error)
	// List returns stored replay ids, newest first, at most limit of them.
	List(ctx context.Context, limit int) ([]string, error)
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
