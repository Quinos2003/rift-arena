package pgstore

import (
	"context"
	"errors"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgconn"

	"github.com/Quinos2003/rift-arena/server/internal/core/domain"
	"github.com/Quinos2003/rift-arena/server/internal/core/ports"
)

// Runs only against a disposable database (the tests drop and recreate the
// accounts table):
//
//	RIFT_TEST_PG_DSN=postgres://localhost:5432/rift_test?sslmode=disable go test ./...
//
// Set RIFT_REQUIRE_POSTGRES=1 in CI to fail instead of skipping.
func dsn(t *testing.T) string {
	t.Helper()
	d := os.Getenv("RIFT_TEST_PG_DSN")
	if d == "" {
		if os.Getenv("RIFT_REQUIRE_POSTGRES") == "1" {
			t.Fatal("RIFT_REQUIRE_POSTGRES=1 but RIFT_TEST_PG_DSN is not set")
		}
		t.Skip("RIFT_TEST_PG_DSN not set")
	}
	return d
}

func fresh(t *testing.T) *Store {
	t.Helper()
	ctx := context.Background()
	s, err := Open(ctx, dsn(t))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(s.Close)
	if _, err := s.pool.Exec(ctx, "DROP TABLE IF EXISTS accounts"); err != nil {
		t.Fatal(err)
	}
	if err := s.migrate(ctx); err != nil {
		t.Fatal(err)
	}
	return s
}

func account(id string) domain.Account {
	a := domain.Account{ID: id, Name: "kite", Rating: domain.NewRating(), CreatedAt: time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)}
	a.SecretHash[0], a.SecretHash[31] = 7, 9
	return a
}

func TestAccountRoundTrip(t *testing.T) {
	s := fresh(t)
	ctx := context.Background()
	a := account("a_0123456789abcdef01")
	if err := s.Create(ctx, a); err != nil {
		t.Fatal(err)
	}
	if err := s.Create(ctx, a); !errors.Is(err, ports.ErrExists) {
		t.Fatalf("duplicate: %v", err)
	}
	got, ok, err := s.Get(ctx, a.ID)
	if err != nil || !ok || got.SecretHash != a.SecretHash || !got.CreatedAt.Equal(a.CreatedAt) || !got.LockedUntil.IsZero() || got.Version != 0 {
		t.Fatalf("get %+v %v %v", got, ok, err)
	}
	got.Rating.R, got.Games, got.Dodges = 1612.5, 4, 1
	got.LockedUntil = a.CreatedAt.Add(time.Hour)
	if err := s.Update(ctx, got); err != nil {
		t.Fatal(err)
	}
	again, _, _ := s.Get(ctx, a.ID)
	if again.Rating.R != 1612.5 || again.Games != 4 || again.Dodges != 1 || !again.LockedUntil.Equal(got.LockedUntil) || again.Version != 1 {
		t.Fatalf("after update %+v", again)
	}
	if n, err := s.Count(ctx); err != nil || n != 1 {
		t.Fatalf("count %d %v", n, err)
	}
	if _, ok, _ := s.Get(ctx, "a_missing"); ok {
		t.Fatal("missing id found")
	}
	if err := s.Update(ctx, domain.Account{ID: "a_missing"}); !errors.Is(err, ports.ErrNotFound) {
		t.Fatalf("update missing: %v", err)
	}
}

// Two writers read version 0; only one may win, the other must see
// ErrConflict rather than silently overwriting.
func TestStaleUpdateConflicts(t *testing.T) {
	s := fresh(t)
	ctx := context.Background()
	a := account("a_conflict000000000")
	if err := s.Create(ctx, a); err != nil {
		t.Fatal(err)
	}
	first, second := a, a
	first.Games, second.Games = 1, 2
	if err := s.Update(ctx, first); err != nil {
		t.Fatal(err)
	}
	if err := s.Update(ctx, second); !errors.Is(err, ports.ErrConflict) {
		t.Fatalf("stale update: %v", err)
	}
	got, _, _ := s.Get(ctx, a.ID)
	if got.Games != 1 {
		t.Fatalf("stale write landed: games %d", got.Games)
	}
}

// Eight servers starting at once against an empty database must all succeed.
func TestConcurrentMigration(t *testing.T) {
	d := dsn(t)
	ctx := context.Background()
	s, err := Open(ctx, d)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.pool.Exec(ctx, "DROP TABLE IF EXISTS accounts"); err != nil {
		t.Fatal(err)
	}
	s.Close()
	var wg sync.WaitGroup
	errs := make([]error, 8)
	for i := range errs {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			st, err := Open(ctx, d)
			if err == nil {
				st.Close()
			}
			errs[i] = err
		}(i)
	}
	wg.Wait()
	for i, err := range errs {
		if err != nil {
			t.Errorf("migrator %d: %v", i, err)
		}
	}
}

func TestOnlyThePrimaryKeyMapsToErrExists(t *testing.T) {
	if !errors.Is(createErr(&pgconn.PgError{Code: "23505", ConstraintName: "accounts_pkey"}), ports.ErrExists) {
		t.Fatal("duplicate primary key must map to ErrExists")
	}
	for _, e := range []*pgconn.PgError{
		{Code: "23505", ConstraintName: "some_other_unique"},
		{Code: "23514", ConstraintName: "accounts_secret_hash_len"},
	} {
		if errors.Is(createErr(e), ports.ErrExists) {
			t.Fatalf("%s on %s must not look like ErrExists", e.Code, e.ConstraintName)
		}
	}
}

func TestOpenErrorsDoNotLeakTheDSN(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	for _, bad := range []string{
		"postgres://rift:hunter2-secret@127.0.0.1:1/none?sslmode=disable&connect_timeout=1",
		"postgres://rift:hunter2-secret@%zz",
	} {
		_, err := Open(ctx, bad)
		if err == nil {
			t.Fatalf("open %q succeeded", bad)
		}
		if strings.Contains(err.Error(), "hunter2") || strings.Contains(err.Error(), "rift:") {
			t.Fatalf("error leaks credentials: %v", err)
		}
	}
}

func TestClassifyRetryableCodes(t *testing.T) {
	for _, code := range []string{"40001", "40P01", "55P03"} {
		if !errors.Is(classify(&pgconn.PgError{Code: code}), ports.ErrRetryable) {
			t.Errorf("%s not retryable", code)
		}
	}
	if errors.Is(classify(&pgconn.PgError{Code: "23505"}), ports.ErrRetryable) {
		t.Error("unique violation must not be retryable")
	}
}
