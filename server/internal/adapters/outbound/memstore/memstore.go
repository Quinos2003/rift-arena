// Package memstore keeps ratings in memory. Good for local play and tests;
// a durable store replaces it in production.
package memstore

import (
	"context"
	"sync"

	"github.com/Quinos2003/rift-arena/server/internal/core/domain"
	"github.com/Quinos2003/rift-arena/server/internal/core/ports"
)

// Ratings is a concurrency-safe in-memory ports.RatingStore.
type Ratings struct {
	mu sync.Mutex
	m  map[string]domain.Rating
}

var _ ports.RatingStore = (*Ratings)(nil)

// NewRatings creates an empty store.
func NewRatings() *Ratings { return &Ratings{m: map[string]domain.Rating{}} }

func (s *Ratings) Get(_ context.Context, token string) (domain.Rating, bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	r, ok := s.m[token]
	return r, ok, nil
}

func (s *Ratings) Put(_ context.Context, token string, r domain.Rating) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.m[token] = r
	return nil
}
