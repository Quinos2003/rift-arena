// Package pgstore persists accounts in Postgres.
package pgstore

import (
	"context"
	_ "embed"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/Quinos2003/rift-arena/server/internal/core/domain"
	"github.com/Quinos2003/rift-arena/server/internal/core/ports"
)

//go:embed schema.sql
var schema string

// Store is a ports.AccountStore backed by a pgx pool.
type Store struct{ pool *pgxpool.Pool }

var _ ports.AccountStore = (*Store)(nil)

// Open connects, checks the connection and applies the idempotent schema.
func Open(ctx context.Context, dsn string) (*Store, error) {
	pool, err := pgxpool.New(ctx, dsn)
	if err != nil {
		return nil, fmt.Errorf("pgstore: connect: %w", err)
	}
	if _, err := pool.Exec(ctx, schema); err != nil {
		pool.Close()
		return nil, fmt.Errorf("pgstore: migrate: %w", err)
	}
	return &Store{pool: pool}, nil
}

// Close releases the pool.
func (s *Store) Close() { s.pool.Close() }

func nullTime(t time.Time) *time.Time {
	if t.IsZero() {
		return nil
	}
	return &t
}

func (s *Store) Create(ctx context.Context, a domain.Account) error {
	_, err := s.pool.Exec(ctx, `
		INSERT INTO accounts (id, name, secret_hash, rating, rd, sigma, games, wins, dodges, locked_until, created_at)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11)`,
		a.ID, a.Name, a.SecretHash[:], a.Rating.R, a.Rating.RD, a.Rating.Sigma,
		a.Games, a.Wins, a.Dodges, nullTime(a.LockedUntil), a.CreatedAt)
	var pgErr *pgconn.PgError
	if errors.As(err, &pgErr) && pgErr.Code == "23505" {
		return ports.ErrExists
	}
	return err
}

func (s *Store) Get(ctx context.Context, id string) (domain.Account, bool, error) {
	var (
		a      domain.Account
		hash   []byte
		locked *time.Time
	)
	err := s.pool.QueryRow(ctx, `
		SELECT id, name, secret_hash, rating, rd, sigma, games, wins, dodges, locked_until, created_at
		FROM accounts WHERE id = $1`, id).
		Scan(&a.ID, &a.Name, &hash, &a.Rating.R, &a.Rating.RD, &a.Rating.Sigma,
			&a.Games, &a.Wins, &a.Dodges, &locked, &a.CreatedAt)
	if errors.Is(err, pgx.ErrNoRows) {
		return domain.Account{}, false, nil
	}
	if err != nil {
		return domain.Account{}, false, err
	}
	if len(hash) != len(a.SecretHash) {
		return domain.Account{}, false, fmt.Errorf("pgstore: account %s has a %d-byte secret hash", id, len(hash))
	}
	copy(a.SecretHash[:], hash)
	if locked != nil {
		a.LockedUntil = *locked
	}
	return a, true, nil
}

func (s *Store) Update(ctx context.Context, a domain.Account) error {
	tag, err := s.pool.Exec(ctx, `
		UPDATE accounts SET name = $2, secret_hash = $3, rating = $4, rd = $5, sigma = $6,
			games = $7, wins = $8, dodges = $9, locked_until = $10
		WHERE id = $1`,
		a.ID, a.Name, a.SecretHash[:], a.Rating.R, a.Rating.RD, a.Rating.Sigma,
		a.Games, a.Wins, a.Dodges, nullTime(a.LockedUntil))
	if err != nil {
		return err
	}
	if tag.RowsAffected() == 0 {
		return ports.ErrNotFound
	}
	return nil
}
