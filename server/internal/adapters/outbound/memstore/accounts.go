package memstore

import (
	"context"
	"errors"
	"sync"

	"github.com/Quinos2003/rift-arena/server/internal/core/domain"
	"github.com/Quinos2003/rift-arena/server/internal/core/ports"
)

// ErrExists is returned when creating an account whose id is taken.
var ErrExists = errors.New("memstore: account exists")

// Accounts is a concurrency-safe in-memory ports.AccountStore.
type Accounts struct {
	mu sync.Mutex
	m  map[string]domain.Account
}

var _ ports.AccountStore = (*Accounts)(nil)

// NewAccounts creates an empty store.
func NewAccounts() *Accounts { return &Accounts{m: map[string]domain.Account{}} }

func (s *Accounts) Create(_ context.Context, a domain.Account) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if _, ok := s.m[a.ID]; ok {
		return ErrExists
	}
	s.m[a.ID] = a
	return nil
}

func (s *Accounts) Get(_ context.Context, id string) (domain.Account, bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	a, ok := s.m[id]
	return a, ok, nil
}

func (s *Accounts) Update(_ context.Context, a domain.Account) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	cur, ok := s.m[a.ID]
	if !ok {
		return ports.ErrNotFound
	}
	if cur.Version != a.Version {
		return ports.ErrConflict
	}
	a.Version++
	s.m[a.ID] = a
	return nil
}

func (s *Accounts) Count(context.Context) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return len(s.m), nil
}
