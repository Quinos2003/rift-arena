package pgstore

import (
	"context"
	"errors"
	"os"
	"testing"
	"time"

	"github.com/Quinos2003/rift-arena/server/internal/core/domain"
	"github.com/Quinos2003/rift-arena/server/internal/core/ports"
)

// Runs only against a disposable database:
//
//	RIFT_TEST_PG_DSN=postgres://localhost:5432/rift_test?sslmode=disable go test ./...
func open(t *testing.T) *Store {
	t.Helper()
	dsn := os.Getenv("RIFT_TEST_PG_DSN")
	if dsn == "" {
		t.Skip("RIFT_TEST_PG_DSN not set")
	}
	ctx := context.Background()
	s, err := Open(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(s.Close)
	if _, err := s.pool.Exec(ctx, "TRUNCATE accounts"); err != nil {
		t.Fatal(err)
	}
	return s
}

func TestAccountRoundTrip(t *testing.T) {
	s := open(t)
	ctx := context.Background()
	created := time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)
	a := domain.Account{ID: "a_0123456789abcdef01", Name: "kite", Rating: domain.NewRating(), CreatedAt: created}
	a.SecretHash[0], a.SecretHash[31] = 7, 9
	if err := s.Create(ctx, a); err != nil {
		t.Fatal(err)
	}
	if err := s.Create(ctx, a); !errors.Is(err, ports.ErrExists) {
		t.Fatalf("duplicate: %v", err)
	}
	got, ok, err := s.Get(ctx, a.ID)
	if err != nil || !ok || got.SecretHash != a.SecretHash || !got.CreatedAt.Equal(created) || !got.LockedUntil.IsZero() {
		t.Fatalf("get %+v %v %v", got, ok, err)
	}
	got.Rating.R, got.Games, got.Dodges = 1612.5, 4, 1
	got.LockedUntil = created.Add(time.Hour)
	if err := s.Update(ctx, got); err != nil {
		t.Fatal(err)
	}
	again, _, _ := s.Get(ctx, a.ID)
	if again.Rating.R != 1612.5 || again.Games != 4 || again.Dodges != 1 || !again.LockedUntil.Equal(got.LockedUntil) {
		t.Fatalf("after update %+v", again)
	}
	if _, ok, _ := s.Get(ctx, "a_missing"); ok {
		t.Fatal("missing id found")
	}
	if err := s.Update(ctx, domain.Account{ID: "a_missing"}); !errors.Is(err, ports.ErrNotFound) {
		t.Fatalf("update missing: %v", err)
	}
}
