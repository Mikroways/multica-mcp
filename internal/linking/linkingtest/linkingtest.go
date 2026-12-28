// Package linkingtest builds a linking.Service for tests: SQLite in a
// temporary directory, fixed test keys and a fake Multica server.
// Only tests use it.
package linkingtest

import (
	"bytes"
	"context"
	"encoding/base64"
	"log/slog"
	"path/filepath"
	"testing"
	"time"

	"github.com/Mikroways/multica-mcp/internal/keyring"
	"github.com/Mikroways/multica-mcp/internal/linking"
	"github.com/Mikroways/multica-mcp/internal/multica"
	"github.com/Mikroways/multica-mcp/internal/multica/multicatest"
	"github.com/Mikroways/multica-mcp/internal/store"
)

// Env is a linking service with its fake Multica.
type Env struct {
	Fake    *multicatest.Server
	Store   *store.Store
	Service *linking.Service
}

func key(b byte) string { return base64.StdEncoding.EncodeToString(bytes.Repeat([]byte{b}, 32)) }

// New returns a service that logs to log. Each change edits the default
// configuration, for example to link many users in one test.
func New(t *testing.T, log *slog.Logger, changes ...func(*linking.Config)) *Env {
	t.Helper()
	fake := multicatest.New(t)
	st, err := store.Open(context.Background(), store.DriverSQLite, filepath.Join(t.TempDir(), "links.db"), store.Options{})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	kr, err := keyring.ParseKeyring([]byte(`{"active":"k1","keys":{"k1":"` + key(1) + `"}}`))
	if err != nil {
		t.Fatal(err)
	}
	mac, _ := keyring.NewMAC(key(2))
	cfg := linking.DefaultConfig()
	for _, change := range changes {
		change(&cfg)
	}
	svc := linking.New(st, kr, mac, multica.New(fake.URL(), nil, "test").WithRetryWait(time.Millisecond), log, cfg)
	return &Env{Fake: fake, Store: st, Service: svc}
}
