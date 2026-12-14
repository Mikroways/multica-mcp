// Package store keeps the account links in Postgres or SQLite.
//
// The store keeps only ciphertexts and HMACs. It never sees a PAT, a PAT ID
// or an email in clear: the linking package encrypts them before Put.
package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/stdlib"
	_ "modernc.org/sqlite" // driver "sqlite"
)

// Drivers.
const (
	DriverPostgres = "postgres"
	DriverSQLite   = "sqlite"
)

// Status of a link.
type Status string

const (
	StatusActive  Status = "active"
	StatusInvalid Status = "invalid"
)

var (
	// ErrNotFound means that the user has no link.
	ErrNotFound = errors.New("store: link not found")
	// ErrConflict means that the row changed between the read and the write.
	ErrConflict = errors.New("store: link changed")
)

// Link is one row of account_links.
type Link struct {
	Issuer, Subject    string // primary key: Keycloak iss and sub
	EmailHMAC          []byte // HMAC of the normalized email, never the email
	Status             Status
	MulticaUserID      string
	PATCiphertext      []byte
	PATIDCiphertext    []byte
	KeyID              string    // key of both ciphertexts
	PATExpiresAt       time.Time // zero: the PAT does not expire
	DefaultWorkspaceID string
	CreatedAt          time.Time
	UpdatedAt          time.Time
	LastUsedAt         time.Time
}

// Store is the account link store.
type Store struct {
	db     *sql.DB
	driver string
}

// Open opens the store and runs the migrations.
// With DriverPostgres and an empty dsn, it uses the PG* environment variables (libpq).
// With DriverSQLite, dsn is a file path.
func Open(ctx context.Context, driver, dsn string, opts Options) (*Store, error) {
	var (
		db  *sql.DB
		err error
	)
	switch driver {
	case DriverPostgres:
		db, err = openPostgres(dsn, opts)
	case DriverSQLite:
		if dsn == "" {
			return nil, errors.New("store: the SQLite path is empty")
		}
		db, err = sql.Open("sqlite", "file:"+dsn+"?_pragma=busy_timeout(5000)&_pragma=journal_mode(WAL)")
		if err == nil {
			db.SetMaxOpenConns(1)
		}
	default:
		return nil, fmt.Errorf("store: unknown driver %q", driver)
	}
	if err != nil {
		return nil, fmt.Errorf("store: open: %w", err)
	}
	s := &Store{db: db, driver: driver}
	if err := s.migrate(ctx); err != nil {
		db.Close()
		return nil, err
	}
	return s, nil
}

// Options are the checks of Open for Postgres.
type Options struct {
	// AllowInsecure allows a connection without TLS (MCP_ALLOW_INSECURE=true,
	// only for local tests).
	AllowInsecure bool
	// RequireChannelBinding needs channel_binding=require in the effective
	// configuration (PGCHANNELBINDING=require).
	RequireChannelBinding bool
	// SSLMode is the expected PGSSLMODE. With "verify-full", the effective
	// configuration must verify the server certificate and host name.
	SSLMode string
}

// openPostgres parses the configuration of pgx (dsn and PG* variables, and a
// service file if PGSERVICE is set), checks the effective configuration and
// opens the database with that same configuration.
func openPostgres(dsn string, opts Options) (*sql.DB, error) {
	cc, err := pgx.ParseConfig(dsn)
	if err != nil {
		return nil, err
	}
	if !opts.AllowInsecure {
		// Each connection attempt of pgx must use TLS: the first one and each
		// fallback (sslmode allow and prefer add an attempt without TLS).
		if cc.TLSConfig == nil {
			return nil, errors.New("store: postgres connection without TLS (check PGSSLMODE and PGSERVICE)")
		}
		for _, fb := range cc.Fallbacks {
			if fb.TLSConfig == nil {
				return nil, errors.New("store: postgres connection without TLS in a fallback (check PGSSLMODE and PGSERVICE)")
			}
		}
	}
	if opts.SSLMode == "verify-full" {
		// pgx verifies the server only when InsecureSkipVerify is false
		// (verify-full). require and verify-ca set it to true, so a service
		// file could turn the check off without the warning of require.
		if cc.TLSConfig != nil && cc.TLSConfig.InsecureSkipVerify {
			return nil, errors.New("store: postgres connection does not verify the server, PGSSLMODE is verify-full (check PGSERVICE)")
		}
		for _, fb := range cc.Fallbacks {
			if fb.TLSConfig != nil && fb.TLSConfig.InsecureSkipVerify {
				return nil, errors.New("store: postgres connection does not verify the server in a fallback, PGSSLMODE is verify-full (check PGSERVICE)")
			}
		}
	}
	if opts.RequireChannelBinding && cc.ChannelBinding != "require" {
		return nil, fmt.Errorf("store: postgres channel binding is %q, not require (check PGCHANNELBINDING and PGSERVICE)", cc.ChannelBinding)
	}
	return stdlib.OpenDB(*cc), nil
}

// Close closes the database.
func (s *Store) Close() error { return s.db.Close() }

// Ping checks the connection.
func (s *Store) Ping(ctx context.Context) error { return s.db.PingContext(ctx) }

// q adapts a query with "?" placeholders to the driver.
func (s *Store) q(query string) string {
	if s.driver != DriverPostgres {
		return query
	}
	var b strings.Builder
	n := 0
	for _, r := range query {
		if r == '?' {
			n++
			b.WriteString("$" + strconv.Itoa(n))
			continue
		}
		b.WriteRune(r)
	}
	return b.String()
}

// t converts a time for the driver. Times are UTC with microsecond precision
// (the precision of Postgres). SQLite keeps them as RFC 3339 text.
func (s *Store) t(v time.Time) any {
	v = v.UTC().Truncate(time.Microsecond)
	if s.driver == DriverSQLite {
		return v.Format(time.RFC3339Nano)
	}
	return v
}

func (s *Store) nt(v time.Time) any {
	if v.IsZero() {
		return nil
	}
	return s.t(v)
}

// timeValue scans a time from Postgres (time.Time) or SQLite (text).
type timeValue struct{ t *time.Time }

func (v timeValue) Scan(src any) error {
	switch x := src.(type) {
	case nil:
		*v.t = time.Time{}
	case time.Time:
		*v.t = x.UTC()
	case string:
		return v.parse(x)
	case []byte:
		return v.parse(string(x))
	default:
		return fmt.Errorf("store: cannot scan %T as time", src)
	}
	return nil
}

func (v timeValue) parse(s string) error {
	t, err := time.Parse(time.RFC3339Nano, s)
	if err != nil {
		return errors.New("store: bad time value")
	}
	*v.t = t.UTC()
	return nil
}

const columns = `keycloak_iss, keycloak_sub, email_hmac, status, multica_user_id,
	pat_ciphertext, pat_id_ciphertext, key_id, pat_expires_at, default_workspace_id,
	created_at, updated_at, last_used_at`

type scanner interface{ Scan(dest ...any) error }

func scanLink(r scanner) (Link, error) {
	var l Link
	var st string
	err := r.Scan(&l.Issuer, &l.Subject, &l.EmailHMAC, &st, &l.MulticaUserID,
		&l.PATCiphertext, &l.PATIDCiphertext, &l.KeyID, timeValue{&l.PATExpiresAt}, &l.DefaultWorkspaceID,
		timeValue{&l.CreatedAt}, timeValue{&l.UpdatedAt}, timeValue{&l.LastUsedAt})
	l.Status = Status(st)
	return l, err
}

// Get returns the link of the user, or ErrNotFound.
func (s *Store) Get(ctx context.Context, iss, sub string) (Link, error) {
	row := s.db.QueryRowContext(ctx, s.q(`SELECT `+columns+` FROM account_links
		WHERE keycloak_iss = ? AND keycloak_sub = ?`), iss, sub)
	l, err := scanLink(row)
	if errors.Is(err, sql.ErrNoRows) {
		return Link{}, ErrNotFound
	}
	if err != nil {
		return Link{}, fmt.Errorf("store: get: %w", err)
	}
	return l, nil
}

// Put inserts the link or replaces all its fields except created_at.
func (s *Store) Put(ctx context.Context, l Link) error {
	_, err := s.db.ExecContext(ctx, s.q(`INSERT INTO account_links (`+columns+`)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT (keycloak_iss, keycloak_sub) DO UPDATE SET
			email_hmac = excluded.email_hmac, status = excluded.status,
			multica_user_id = excluded.multica_user_id, pat_ciphertext = excluded.pat_ciphertext,
			pat_id_ciphertext = excluded.pat_id_ciphertext, key_id = excluded.key_id,
			pat_expires_at = excluded.pat_expires_at, default_workspace_id = excluded.default_workspace_id,
			updated_at = excluded.updated_at, last_used_at = excluded.last_used_at`),
		l.Issuer, l.Subject, l.EmailHMAC, string(l.Status), l.MulticaUserID,
		l.PATCiphertext, l.PATIDCiphertext, l.KeyID, s.nt(l.PATExpiresAt), l.DefaultWorkspaceID,
		s.t(l.CreatedAt), s.t(l.UpdatedAt), s.t(l.LastUsedAt))
	if err != nil {
		return fmt.Errorf("store: put: %w", err)
	}
	return nil
}

// exec runs an UPDATE or DELETE of one row and returns ErrNotFound if no row changed.
func (s *Store) exec(ctx context.Context, op, query string, args ...any) error {
	res, err := s.db.ExecContext(ctx, s.q(query), args...)
	if err != nil {
		return fmt.Errorf("store: %s: %w", op, err)
	}
	n, err := res.RowsAffected()
	if err != nil {
		return fmt.Errorf("store: %s: %w", op, err)
	}
	if n == 0 {
		return ErrNotFound
	}
	return nil
}

// SetStatus changes the status of the link.
func (s *Store) SetStatus(ctx context.Context, iss, sub string, st Status, at time.Time) error {
	return s.exec(ctx, "set status", `UPDATE account_links SET status = ?, updated_at = ?
		WHERE keycloak_iss = ? AND keycloak_sub = ?`, string(st), s.t(at), iss, sub)
}

// SetPATExpiry changes the expiration of the PAT.
func (s *Store) SetPATExpiry(ctx context.Context, iss, sub string, exp, at time.Time) error {
	return s.exec(ctx, "set expiry", `UPDATE account_links SET pat_expires_at = ?, updated_at = ?
		WHERE keycloak_iss = ? AND keycloak_sub = ?`, s.nt(exp), s.t(at), iss, sub)
}

// SetStatusIf changes the status only if the row is still the version l:
// the same PAT ID ciphertext. Each Seal has a new random nonce, so a new link
// or a re-encryption makes a new version. Otherwise it returns ErrConflict.
func (s *Store) SetStatusIf(ctx context.Context, l Link, st Status, at time.Time) error {
	err := s.exec(ctx, "set status", `UPDATE account_links SET status = ?, updated_at = ?
		WHERE keycloak_iss = ? AND keycloak_sub = ? AND pat_id_ciphertext = ?`,
		string(st), s.t(at), l.Issuer, l.Subject, l.PATIDCiphertext)
	if errors.Is(err, ErrNotFound) {
		return ErrConflict
	}
	return err
}

// DeleteIf removes the link only if the row is still the version l.
// Otherwise it returns ErrConflict.
func (s *Store) DeleteIf(ctx context.Context, l Link) error {
	err := s.exec(ctx, "delete", `DELETE FROM account_links
		WHERE keycloak_iss = ? AND keycloak_sub = ? AND pat_id_ciphertext = ?`,
		l.Issuer, l.Subject, l.PATIDCiphertext)
	if errors.Is(err, ErrNotFound) {
		return ErrConflict
	}
	return err
}

// Touch records the last use of the link.
func (s *Store) Touch(ctx context.Context, iss, sub string, at time.Time) error {
	return s.exec(ctx, "touch", `UPDATE account_links SET last_used_at = ?
		WHERE keycloak_iss = ? AND keycloak_sub = ?`, s.t(at), iss, sub)
}

// Delete removes the link.
func (s *Store) Delete(ctx context.Context, iss, sub string) error {
	return s.exec(ctx, "delete", `DELETE FROM account_links WHERE keycloak_iss = ? AND keycloak_sub = ?`, iss, sub)
}

func (s *Store) list(ctx context.Context, op, query string, args ...any) ([]Link, error) {
	rows, err := s.db.QueryContext(ctx, s.q(`SELECT `+columns+` FROM account_links WHERE `+query), args...)
	if err != nil {
		return nil, fmt.Errorf("store: %s: %w", op, err)
	}
	defer rows.Close()
	var out []Link
	for rows.Next() {
		l, err := scanLink(rows)
		if err != nil {
			return nil, fmt.Errorf("store: %s: %w", op, err)
		}
		out = append(out, l)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("store: %s: %w", op, err)
	}
	return out, nil
}

// ListStale returns the invalid links and the links not used since unusedBefore.
func (s *Store) ListStale(ctx context.Context, unusedBefore time.Time) ([]Link, error) {
	return s.list(ctx, "list stale", `status = ? OR last_used_at < ?`, string(StatusInvalid), s.t(unusedBefore))
}

// ListNotKey returns the links encrypted with a key other than keyID.
func (s *Store) ListNotKey(ctx context.Context, keyID string) ([]Link, error) {
	return s.list(ctx, "list by key", `key_id <> ?`, keyID)
}

// Recrypt replaces both ciphertexts and the key ID, only if the row is still
// the version old (same key ID and same pat_id_ciphertext). Otherwise it
// returns ErrConflict.
func (s *Store) Recrypt(ctx context.Context, old Link, newKeyID string, patCT, patIDCT []byte, at time.Time) error {
	err := s.exec(ctx, "recrypt", `UPDATE account_links
		SET key_id = ?, pat_ciphertext = ?, pat_id_ciphertext = ?, updated_at = ?
		WHERE keycloak_iss = ? AND keycloak_sub = ? AND key_id = ? AND pat_id_ciphertext = ?`,
		newKeyID, patCT, patIDCT, s.t(at), old.Issuer, old.Subject, old.KeyID, old.PATIDCiphertext)
	if errors.Is(err, ErrNotFound) {
		return ErrConflict
	}
	return err
}
