//go:build postgres

package store

import (
	"context"
	"sync"
	"testing"
)

// Many replicas start at the same time on an empty database: each Open runs
// the migrations. All of them must start, and each migration runs only once.
func TestMigrateConcurrentOpen(t *testing.T) {
	checkConcurrentOpen(t, openTest(t))
}

// Same test on a database with default_transaction_isolation = 'repeatable
// read'. With that default, a replica that waits for the lock reads an old
// snapshot and runs a migration again, if migrate does not set READ COMMITTED.
func TestMigrateConcurrentOpenRepeatableRead(t *testing.T) {
	ctx := context.Background()
	s := openTest(t)
	if _, err := s.db.ExecContext(ctx, `DO $$ BEGIN EXECUTE format('ALTER DATABASE %I SET default_transaction_isolation = %L', current_database(), 'repeatable read'); END $$`); err != nil {
		t.Skipf("cannot change the default isolation of the test database: %v", err)
	}
	t.Cleanup(func() {
		if _, err := s.db.ExecContext(ctx, `DO $$ BEGIN EXECUTE format('ALTER DATABASE %I RESET default_transaction_isolation', current_database()); END $$`); err != nil {
			t.Errorf("reset default_transaction_isolation: %v", err)
		}
	})
	checkConcurrentOpen(t, s)
}

func checkConcurrentOpen(t *testing.T, s *Store) {
	t.Helper()
	ctx := context.Background()
	if _, err := s.db.ExecContext(ctx, `DROP TABLE IF EXISTS account_links, schema_migrations`); err != nil {
		t.Fatal(err)
	}

	const replicas = 8
	var wg sync.WaitGroup
	start := make(chan struct{})
	errs := make(chan error, replicas)
	for range replicas {
		wg.Add(1)
		go func() {
			defer wg.Done()
			<-start
			r, err := Open(ctx, DriverPostgres, "", Options{AllowInsecure: true})
			if err != nil {
				errs <- err
				return
			}
			r.Close()
		}()
	}
	close(start)
	wg.Wait()
	close(errs)
	for err := range errs {
		t.Errorf("Open: %v", err)
	}

	var rows, maxVersion int
	if err := s.db.QueryRowContext(ctx, `SELECT COUNT(*), COALESCE(MAX(version), 0) FROM schema_migrations`).Scan(&rows, &maxVersion); err != nil {
		t.Fatal(err)
	}
	last := migrations[len(migrations)-1].version
	if rows != len(migrations) || maxVersion != last {
		t.Fatalf("schema_migrations: %d rows, max version %d; want %d rows, max version %d", rows, maxVersion, len(migrations), last)
	}

	// A second start on a migrated database changes nothing.
	again, err := Open(ctx, DriverPostgres, "", Options{AllowInsecure: true})
	if err != nil {
		t.Fatalf("Open on a migrated database: %v", err)
	}
	again.Close()
	if err := s.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM schema_migrations`).Scan(&rows); err != nil {
		t.Fatal(err)
	}
	if rows != len(migrations) {
		t.Fatalf("schema_migrations after a second Open: %d rows, want %d", rows, len(migrations))
	}
}
