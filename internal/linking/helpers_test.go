package linking

import (
	"bytes"
	"context"
	"encoding/base64"
	"io"
	"log/slog"
	"net/http"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/Mikroways/multica-mcp/internal/keyring"
	"github.com/Mikroways/multica-mcp/internal/multica"
	"github.com/Mikroways/multica-mcp/internal/multica/multicatest"
	"github.com/Mikroways/multica-mcp/internal/oauth"
	"github.com/Mikroways/multica-mcp/internal/store"
)

const (
	testIssuer = "https://idp.example/auth/realms/acme"
	anaEmail   = "ana.perez@example.com"
)

var ws1 = multicatest.Workspace{ID: "ws-1", Name: "Acme", Slug: "acme", IssuePrefix: "MW"}

type clock struct {
	mu sync.Mutex
	t  time.Time
}

func (c *clock) now() time.Time { c.mu.Lock(); defer c.mu.Unlock(); return c.t }
func (c *clock) add(d time.Duration) {
	c.mu.Lock()
	c.t = c.t.Add(d)
	c.mu.Unlock()
}

type env struct {
	fake  *multicatest.Server
	st    *store.Store
	kr    *keyring.Keyring
	mac   *keyring.MAC
	clock *clock
	svc   *Service
	logs  *bytes.Buffer
}

func b64key(b byte) string { return base64.StdEncoding.EncodeToString(bytes.Repeat([]byte{b}, 32)) }

func ring(t *testing.T, active string, ids ...string) *keyring.Keyring {
	t.Helper()
	js := `{"active":"` + active + `","keys":{`
	for i, id := range ids {
		if i > 0 {
			js += ","
		}
		js += `"` + id + `":"` + b64key(byte(10+i)) + `"`
	}
	kr, err := keyring.ParseKeyring([]byte(js + "}}"))
	if err != nil {
		t.Fatal(err)
	}
	return kr
}

func newEnv(t *testing.T) *env {
	t.Helper()
	fake := multicatest.New(t)
	st, err := store.Open(context.Background(), store.DriverSQLite, filepath.Join(t.TempDir(), "l.db"), store.Options{})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	mac, _ := keyring.NewMAC(b64key(99))
	e := &env{fake: fake, st: st, kr: ring(t, "k1", "k1"), mac: mac,
		clock: &clock{t: time.Now()}, logs: &bytes.Buffer{}}
	e.svc = e.service(e.kr)
	return e
}

func (e *env) service(kr *keyring.Keyring) *Service {
	cfg := DefaultConfig()
	cfg.Now = e.clock.now
	mc := multica.New(e.fake.URL(), &http.Client{Timeout: 5 * time.Second}, "test").WithRetryWait(time.Millisecond)
	return New(e.st, kr, e.mac, mc, slog.New(slog.NewJSONHandler(io.MultiWriter(e.logs), nil)), cfg)
}

func ident(sub, email string) oauth.Identity {
	return oauth.Identity{Issuer: testIssuer, Subject: sub, Email: email, EmailVerified: true}
}

// link runs the whole flow and fails the test on error. It moves the fake
// clock past the Multica limit of one code per minute.
func (e *env) link(t *testing.T, id oauth.Identity) {
	t.Helper()
	e.fake.Advance(61 * time.Second)
	e.clock.add(61 * time.Second)
	if _, err := e.svc.StartLink(context.Background(), id); err != nil {
		t.Fatalf("StartLink: %v", err)
	}
	if err := e.svc.ConfirmCode(context.Background(), id, e.fake.Code(id.Email)); err != nil {
		t.Fatalf("ConfirmCode: %v", err)
	}
}

// lastPAT returns the last PAT that the fake issued.
func (e *env) lastPAT(t *testing.T) string {
	t.Helper()
	p := e.fake.PATs()
	if len(p) == 0 {
		t.Fatal("no PAT issued")
	}
	return p[len(p)-1]
}
