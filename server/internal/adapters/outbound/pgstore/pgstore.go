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

// migrationLockKey names the advisory lock that serialises schema setup
// across server instances starting at the same time.
const migrationLockKey = "rift-arena/schema"

// lockTimeout bounds how long a write waits on a row lock before failing
// with a retryable error instead of piling up.
const lockTimeout = "2s"

// Store is a ports.AccountStore backed by a pgx pool.
type Store struct{ pool *pgxpool.Pool }

var _ ports.AccountStore = (*Store)(nil)

// Open connects and applies the schema. Errors never include the DSN,
// which may carry a password.
func Open(ctx context.Context, dsn string) (*Store, error) {
	cfg, err := pgxpool.ParseConfig(dsn)
	if err != nil {
		return nil, errors.New("pgstore: invalid database URL")
	}
	pool, err := pgxpool.NewWithConfig(ctx, cfg)
	if err != nil {
		return nil, errors.New("pgstore: cannot create connection pool")
	}
	if err := pool.Ping(ctx); err != nil {
		pool.Close()
		return nil, fmt.Errorf("pgstore: cannot reach database%s", pgCode(err))
	}
	s := &Store{pool: pool}
	if err := s.migrate(ctx); err != nil {
		pool.Close()
		return nil, err
	}
	return s, nil
}

// pgCode renders a server error code, never connection details.
func pgCode(err error) string {
	var pgErr *pgconn.PgError
	if errors.As(err, &pgErr) {
		return " (SQLSTATE " + pgErr.Code + ")"
	}
	return ""
}

// migrate applies the schema in one transaction under an advisory lock, so
// concurrent starters run it one after another instead of racing on the
// catalog.
func (s *Store) migrate(ctx context.Context) error {
	return s.inTx(ctx, func(tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, "SELECT pg_advisory_xact_lock(hashtextextended($1, 0))", migrationLockKey); err != nil {
			return fmt.Errorf("pgstore: migration lock%s", pgCode(err))
		}
		if _, err := tx.Exec(ctx, schema); err != nil {
			return fmt.Errorf("pgstore: migrate%s", pgCode(err))
		}
		return nil
	})
}

// inTx runs fn in a transaction with a bounded lock wait. Rollback uses a
// context that survives cancellation so a cancelled request cannot leave the
// connection mid-transaction.
func (s *Store) inTx(ctx context.Context, fn func(pgx.Tx) error) error {
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return classify(err)
	}
	defer func() { _ = tx.Rollback(context.WithoutCancel(ctx)) }()
	if _, err := tx.Exec(ctx, "SET LOCAL lock_timeout = '"+lockTimeout+"'"); err != nil {
		return classify(err)
	}
	if err := fn(tx); err != nil {
		return classify(err)
	}
	return classify(tx.Commit(ctx))
}

// classify maps transient Postgres failures to ports.ErrRetryable.
func classify(err error) error {
	var pgErr *pgconn.PgError
	if errors.As(err, &pgErr) {
		switch pgErr.Code {
		case "40001", "40P01", "55P03": // serialization failure, deadlock, lock not available
			return fmt.Errorf("%w: SQLSTATE %s", ports.ErrRetryable, pgErr.Code)
		}
	}
	return err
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
		INSERT INTO accounts (id, name, secret_hash, rating, rd, sigma, games, wins, dodges, locked_until, created_at, version)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, 0)`,
		a.ID, a.Name, a.SecretHash[:], a.Rating.R, a.Rating.RD, a.Rating.Sigma,
		a.Games, a.Wins, a.Dodges, nullTime(a.LockedUntil), a.CreatedAt)
	return createErr(err)
}

// createErr maps a duplicate primary key, and only that, to ErrExists; any
// other unique or check violation is a real error.
func createErr(err error) error {
	var pgErr *pgconn.PgError
	if errors.As(err, &pgErr) && pgErr.Code == "23505" && pgErr.ConstraintName == "accounts_pkey" {
		return ports.ErrExists
	}
	return classify(err)
}

func (s *Store) Get(ctx context.Context, id string) (domain.Account, bool, error) {
	var (
		a      domain.Account
		hash   []byte
		locked *time.Time
	)
	err := s.pool.QueryRow(ctx, `
		SELECT id, name, secret_hash, rating, rd, sigma, games, wins, dodges, locked_until, created_at, version
		FROM accounts WHERE id = $1`, id).
		Scan(&a.ID, &a.Name, &hash, &a.Rating.R, &a.Rating.RD, &a.Rating.Sigma,
			&a.Games, &a.Wins, &a.Dodges, &locked, &a.CreatedAt, &a.Version)
	if errors.Is(err, pgx.ErrNoRows) {
		return domain.Account{}, false, nil
	}
	if err != nil {
		return domain.Account{}, false, classify(err)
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

// Update writes a only if the row still has a.Version (compare-and-swap),
// so two match results for one account cannot overwrite each other.
func (s *Store) Update(ctx context.Context, a domain.Account) error {
	return s.inTx(ctx, func(tx pgx.Tx) error {
		tag, err := tx.Exec(ctx, `
			UPDATE accounts SET name = $3, secret_hash = $4, rating = $5, rd = $6, sigma = $7,
				games = $8, wins = $9, dodges = $10, locked_until = $11, version = version + 1
			WHERE id = $1 AND version = $2`,
			a.ID, a.Version, a.Name, a.SecretHash[:], a.Rating.R, a.Rating.RD, a.Rating.Sigma,
			a.Games, a.Wins, a.Dodges, nullTime(a.LockedUntil))
		if err != nil {
			return err
		}
		if tag.RowsAffected() == 1 {
			return nil
		}
		var exists bool
		if err := tx.QueryRow(ctx, "SELECT EXISTS (SELECT 1 FROM accounts WHERE id = $1)", a.ID).Scan(&exists); err != nil {
			return err
		}
		if !exists {
			return ports.ErrNotFound
		}
		return ports.ErrConflict
	})
}

func (s *Store) Count(ctx context.Context) (int, error) {
	var n int
	err := s.pool.QueryRow(ctx, "SELECT count(*) FROM accounts").Scan(&n)
	return n, classify(err)
}
