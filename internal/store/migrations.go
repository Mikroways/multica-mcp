package store

import (
	"context"
	"database/sql"
	"fmt"
)

// migration is one schema change. Each driver has its own SQL.
type migration struct {
	version          int
	postgres, sqlite string
}

// migrations run in order. Never change a migration that is released: add a new one.
var migrations = []migration{
	{
		version: 1,
		postgres: `CREATE TABLE account_links (
			keycloak_iss         TEXT        NOT NULL,
			keycloak_sub         TEXT        NOT NULL,
			email_hmac           BYTEA       NOT NULL,
			status               TEXT        NOT NULL CHECK (status IN ('active', 'invalid')),
			multica_user_id      TEXT        NOT NULL,
			pat_ciphertext       BYTEA       NOT NULL,
			pat_id_ciphertext    BYTEA       NOT NULL,
			key_id               TEXT        NOT NULL,
			pat_expires_at       TIMESTAMPTZ,
			default_workspace_id TEXT        NOT NULL DEFAULT '',
			created_at           TIMESTAMPTZ NOT NULL,
			updated_at           TIMESTAMPTZ NOT NULL,
			last_used_at         TIMESTAMPTZ NOT NULL,
			PRIMARY KEY (keycloak_iss, keycloak_sub)
		)`,
		sqlite: `CREATE TABLE account_links (
			keycloak_iss         TEXT NOT NULL,
			keycloak_sub         TEXT NOT NULL,
			email_hmac           BLOB NOT NULL,
			status               TEXT NOT NULL CHECK (status IN ('active', 'invalid')),
			multica_user_id      TEXT NOT NULL,
			pat_ciphertext       BLOB NOT NULL,
			pat_id_ciphertext    BLOB NOT NULL,
			key_id               TEXT NOT NULL,
			pat_expires_at       TEXT,
			default_workspace_id TEXT NOT NULL DEFAULT '',
			created_at           TEXT NOT NULL,
			updated_at           TEXT NOT NULL,
			last_used_at         TEXT NOT NULL,
			PRIMARY KEY (keycloak_iss, keycloak_sub)
		)`,
	},
}

// migrate applies the pending migrations in one transaction.
// In Postgres, an advisory lock stops two replicas from migrating at the same time.
// The transaction is READ COMMITTED: after the lock, the read of
// schema_migrations sees the migrations of the replica that had the lock,
// also when the database default is REPEATABLE READ or SERIALIZABLE.
func (s *Store) migrate(ctx context.Context) error {
	var opts *sql.TxOptions
	if s.driver == DriverPostgres {
		opts = &sql.TxOptions{Isolation: sql.LevelReadCommitted}
	}
	tx, err := s.db.BeginTx(ctx, opts)
	if err != nil {
		return fmt.Errorf("store: migrate: %w", err)
	}
	defer tx.Rollback()
	if s.driver == DriverPostgres {
		// 0x6d6d6370 = "mmcp".
		if _, err := tx.ExecContext(ctx, `SELECT pg_advisory_xact_lock(1835885424)`); err != nil {
			return fmt.Errorf("store: migrate lock: %w", err)
		}
	}
	if _, err := tx.ExecContext(ctx, `CREATE TABLE IF NOT EXISTS schema_migrations (version INTEGER PRIMARY KEY)`); err != nil {
		return fmt.Errorf("store: migrate: %w", err)
	}
	var current int
	if err := tx.QueryRowContext(ctx, `SELECT COALESCE(MAX(version), 0) FROM schema_migrations`).Scan(&current); err != nil {
		return fmt.Errorf("store: migrate: %w", err)
	}
	for _, m := range migrations {
		if m.version <= current {
			continue
		}
		stmt := m.sqlite
		if s.driver == DriverPostgres {
			stmt = m.postgres
		}
		if _, err := tx.ExecContext(ctx, stmt); err != nil {
			return fmt.Errorf("store: migration %d: %w", m.version, err)
		}
		if _, err := tx.ExecContext(ctx, s.q(`INSERT INTO schema_migrations (version) VALUES (?)`), m.version); err != nil {
			return fmt.Errorf("store: migration %d: %w", m.version, err)
		}
	}
	return tx.Commit()
}
