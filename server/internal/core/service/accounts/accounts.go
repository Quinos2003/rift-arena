// Package accounts registers players and authenticates them with a
// server-issued secret. Only the secret's SHA-256 is stored and the check is
// constant time.
package accounts

import (
	"context"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"math"
	"regexp"
	"sync"
	"time"

	"github.com/Quinos2003/rift-arena/server/internal/core/domain"
	"github.com/Quinos2003/rift-arena/server/internal/core/ports"
)

// ErrBadCredentials covers unknown ids and wrong secrets alike, so callers
// cannot probe which ids exist.
var ErrBadCredentials = errors.New("accounts: bad credentials")

var (
	idRe     = regexp.MustCompile(`^a_[0-9a-f]{18}$`)
	secretRe = regexp.MustCompile(`^[0-9a-f]{64}$`)
)

// ErrRateLimited means the address registered too many accounts recently.
type ErrRateLimited struct{ RetryAfter time.Duration }

func (e ErrRateLimited) Error() string { return "accounts: registration rate limited" }

// ErrFull means the account cap is reached.
var ErrFull = errors.New("accounts: account limit reached")

// Limits bounds account creation.
type Limits struct {
	MaxAccounts    int           // total accounts the store may hold
	RegisterBurst  float64       // registrations an address may make at once
	RegisterRefill time.Duration // time to earn one more registration
	MaxTrackedIPs  int           // limiter memory bound
}

// DefaultLimits allows 3 quick registrations per address, then one every
// 20 minutes, and 100k accounts in total.
func DefaultLimits() Limits {
	return Limits{MaxAccounts: 100_000, RegisterBurst: 3, RegisterRefill: 20 * time.Minute, MaxTrackedIPs: 50_000}
}

type bucket struct {
	tokens float64
	last   time.Time
}

// Service manages accounts. It is safe for concurrent use.
type Service struct {
	store  ports.AccountStore
	rand   ports.Entropy
	clock  ports.Clock
	limits Limits

	mu      sync.Mutex
	buckets map[string]*bucket
}

// New creates the service with DefaultLimits.
func New(store ports.AccountStore, rand ports.Entropy, clock ports.Clock) *Service {
	return &Service{store: store, rand: rand, clock: clock, limits: DefaultLimits(), buckets: map[string]*bucket{}}
}

// SetLimits replaces the limits (call before use).
func (s *Service) SetLimits(l Limits) { s.limits = l }

// allow spends one registration token for ip.
func (s *Service) allow(ip string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	now := s.clock.Now()
	perSec := 1 / s.limits.RegisterRefill.Seconds()
	b, ok := s.buckets[ip]
	if !ok {
		if len(s.buckets) >= s.limits.MaxTrackedIPs {
			s.evictFull(now, perSec)
		}
		if len(s.buckets) >= s.limits.MaxTrackedIPs {
			return ErrRateLimited{RetryAfter: s.limits.RegisterRefill}
		}
		b = &bucket{tokens: s.limits.RegisterBurst, last: now}
		s.buckets[ip] = b
	}
	b.tokens = math.Min(s.limits.RegisterBurst, b.tokens+now.Sub(b.last).Seconds()*perSec)
	b.last = now
	if b.tokens < 1 {
		wait := time.Duration((1 - b.tokens) / perSec * float64(time.Second))
		return ErrRateLimited{RetryAfter: wait}
	}
	b.tokens--
	return nil
}

// evictFull forgets addresses whose bucket has refilled; they would get a
// full bucket again anyway.
func (s *Service) evictFull(now time.Time, perSec float64) {
	for ip, b := range s.buckets {
		if b.tokens+now.Sub(b.last).Seconds()*perSec >= s.limits.RegisterBurst {
			delete(s.buckets, ip)
		}
	}
}

func (s *Service) randomHex(n int) (string, error) {
	b := make([]byte, n)
	if _, err := io.ReadFull(s.rand, b); err != nil {
		return "", fmt.Errorf("accounts: entropy: %w", err)
	}
	return hex.EncodeToString(b), nil
}

// HashSecret is the stored form of a secret.
func HashSecret(secret string) [32]byte { return sha256.Sum256([]byte(secret)) }

// Register creates an account for a client at ip and returns it with the
// plaintext secret, which is shown to the client exactly once.
func (s *Service) Register(ctx context.Context, name, ip string) (domain.Account, string, error) {
	if err := s.allow(ip); err != nil {
		return domain.Account{}, "", err
	}
	n, err := s.store.Count(ctx)
	if err != nil {
		return domain.Account{}, "", err
	}
	if n >= s.limits.MaxAccounts {
		return domain.Account{}, "", ErrFull
	}
	id, err := s.randomHex(9)
	if err != nil {
		return domain.Account{}, "", err
	}
	secret, err := s.randomHex(32)
	if err != nil {
		return domain.Account{}, "", err
	}
	a := domain.Account{
		ID: "a_" + id, Name: name, SecretHash: HashSecret(secret),
		Rating: domain.NewRating(), CreatedAt: s.clock.Now(),
	}
	if err := s.store.Create(ctx, a); err != nil {
		return domain.Account{}, "", err
	}
	return a, secret, nil
}

// dummyHash keeps the work for unknown ids equal to the work for known ones.
var dummyHash = sha256.Sum256([]byte("rift-arena-no-such-account"))

// Authenticate returns the account if secret matches.
func (s *Service) Authenticate(ctx context.Context, id, secret string) (domain.Account, error) {
	if !idRe.MatchString(id) || !secretRe.MatchString(secret) {
		return domain.Account{}, ErrBadCredentials
	}
	a, ok, err := s.store.Get(ctx, id)
	if err != nil {
		return domain.Account{}, err
	}
	want := dummyHash
	if ok {
		want = a.SecretHash
	}
	got := HashSecret(secret)
	if subtle.ConstantTimeCompare(got[:], want[:]) != 1 || !ok {
		return domain.Account{}, ErrBadCredentials
	}
	return a, nil
}
