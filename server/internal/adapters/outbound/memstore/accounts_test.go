package memstore

import (
	"context"
	"errors"
	"testing"

	"github.com/Quinos2003/rift-arena/server/internal/core/domain"
	"github.com/Quinos2003/rift-arena/server/internal/core/ports"
)

func TestAccountsCRUD(t *testing.T) {
	ctx := context.Background()
	s := NewAccounts()
	a := domain.Account{ID: "a1", Name: "kite", Rating: domain.NewRating()}
	if err := s.Create(ctx, a); err != nil {
		t.Fatal(err)
	}
	if err := s.Create(ctx, a); !errors.Is(err, ports.ErrExists) {
		t.Fatalf("duplicate create: %v", err)
	}
	a.Games = 3
	if err := s.Update(ctx, a); err != nil {
		t.Fatal(err)
	}
	got, ok, _ := s.Get(ctx, "a1")
	if !ok || got.Games != 3 || got.Version != 1 {
		t.Fatalf("got %+v", got)
	}
	// A second writer still holding version 0 loses.
	if err := s.Update(ctx, a); !errors.Is(err, ports.ErrConflict) {
		t.Fatalf("stale update: %v", err)
	}
	if n, _ := s.Count(ctx); n != 1 {
		t.Fatalf("count %d", n)
	}
	if err := s.Update(ctx, domain.Account{ID: "nope"}); !errors.Is(err, ports.ErrNotFound) {
		t.Fatalf("update missing: %v", err)
	}
}
