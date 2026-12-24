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
	"regexp"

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

// Service manages accounts.
type Service struct {
	store ports.AccountStore
	rand  ports.Entropy
	clock ports.Clock
}

// New creates the service.
func New(store ports.AccountStore, rand ports.Entropy, clock ports.Clock) *Service {
	return &Service{store: store, rand: rand, clock: clock}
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

// Register creates an account and returns it with the plaintext secret,
// which is shown to the client exactly once.
func (s *Service) Register(ctx context.Context, name string) (domain.Account, string, error) {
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
