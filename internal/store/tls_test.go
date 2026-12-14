package store

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// pgEnv sets the PG* variables for a Postgres that does not answer (port 1).
// Open checks the effective configuration of pgx before it connects, so a
// rejected configuration fails with errInsecure and never reaches the network.
func pgEnv(t *testing.T, vars map[string]string) {
	t.Helper()
	for _, k := range []string{"PGSERVICE", "PGSERVICEFILE", "PGSSLMODE", "PGSSLROOTCERT", "PGCHANNELBINDING",
		"PGSSLCERT", "PGSSLKEY", "PGSSLNEGOTIATION"} {
		t.Setenv(k, "")
		os.Unsetenv(k)
	}
	t.Setenv("PGHOST", "127.0.0.1")
	t.Setenv("PGPORT", "1")
	t.Setenv("PGUSER", "mcp")
	t.Setenv("PGDATABASE", "mcp")
	t.Setenv("PGCONNECT_TIMEOUT", "1")
	for k, v := range vars {
		t.Setenv(k, v)
	}
}

func openPG(t *testing.T, opts Options) error {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	s, err := Open(ctx, DriverPostgres, "", opts)
	if err == nil {
		s.Close()
	}
	return err
}

// Every connection attempt of pgx must use TLS: the first one and each
// fallback. disable has no TLS; allow and prefer have an attempt without TLS.
func TestOpenRejectsPostgresWithoutTLS(t *testing.T) {
	for _, mode := range []string{"disable", "allow", "prefer"} {
		t.Run(mode, func(t *testing.T) {
			pgEnv(t, map[string]string{"PGSSLMODE": mode})
			if err := openPG(t, Options{}); err == nil || !strings.Contains(err.Error(), "without TLS") {
				t.Fatalf("PGSSLMODE=%s: err = %v", mode, err)
			}
		})
	}
}

// require and verify-full pass the check. The connection then fails, because
// nothing answers on port 1.
func TestOpenAcceptsPostgresWithTLS(t *testing.T) {
	pgEnv(t, map[string]string{"PGSSLMODE": "require"})
	err := openPG(t, Options{})
	if err == nil || strings.Contains(err.Error(), "without TLS") {
		t.Fatalf("require: err = %v", err)
	}
}

// A service file has priority over the environment in pgx. The check sees the
// effective configuration, not PGSSLMODE.
func TestOpenChecksTheServiceFile(t *testing.T) {
	file := filepath.Join(t.TempDir(), "pg_service.conf")
	if err := os.WriteFile(file, []byte("[mcp]\nsslmode=disable\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	pgEnv(t, map[string]string{"PGSSLMODE": "verify-full", "PGSERVICEFILE": file, "PGSERVICE": "mcp"})
	if err := openPG(t, Options{}); err == nil || !strings.Contains(err.Error(), "without TLS") {
		t.Fatalf("service file with sslmode=disable: err = %v", err)
	}
}

// MCP_ALLOW_INSECURE=true (local tests) allows a connection without TLS.
func TestOpenAllowInsecure(t *testing.T) {
	pgEnv(t, map[string]string{"PGSSLMODE": "disable"})
	err := openPG(t, Options{AllowInsecure: true})
	if err == nil || strings.Contains(err.Error(), "without TLS") {
		t.Fatalf("insecure: err = %v", err)
	}
}

// With RequireChannelBinding, the effective channel_binding of pgx must be
// require. Without it, a service file could turn it off without a warning.
func TestOpenRequireChannelBinding(t *testing.T) {
	pgEnv(t, map[string]string{"PGSSLMODE": "require"})
	if err := openPG(t, Options{RequireChannelBinding: true}); err == nil || !strings.Contains(err.Error(), "channel binding") {
		t.Fatalf("without PGCHANNELBINDING: err = %v", err)
	}
	pgEnv(t, map[string]string{"PGSSLMODE": "require", "PGCHANNELBINDING": "require"})
	err := openPG(t, Options{RequireChannelBinding: true})
	if err == nil || strings.Contains(err.Error(), "channel binding") || strings.Contains(err.Error(), "without TLS") {
		t.Fatalf("PGCHANNELBINDING=require: err = %v", err)
	}
}
