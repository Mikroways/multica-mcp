//go:build postgres

package store

import (
	"context"
	"testing"
)

// With the build tag "postgres", the suite runs on the Postgres of the PG*
// environment variables. Each test starts with an empty table.
func init() {
	openTest = func(t *testing.T) *Store {
		t.Helper()
		s, err := Open(context.Background(), DriverPostgres, "", Options{AllowInsecure: true})
		if err != nil {
			t.Fatal(err)
		}
		if _, err := s.db.Exec("DELETE FROM account_links"); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { s.Close() })
		return s
	}
}
