//go:build contract

// Contract test of the linking flow against a real Multica (the pinned
// version of test/contract/multica.env, or the one of MULTICA_CONTRACT_IMAGE).
// Run it with test/contract/run.sh. It needs MULTICA_CONTRACT_URL,
// MULTICA_CONTRACT_DEV_CODE (the development code of that Multica) and
// MULTICA_CONTRACT_COMMIT (the start of its commit).
package linking

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Mikroways/multica-mcp/internal/keyring"
	"github.com/Mikroways/multica-mcp/internal/multica"
	"github.com/Mikroways/multica-mcp/internal/store"
)

// recorder wraps the real client. It keeps the JWT and the PATs in memory,
// for the checks of the test, and creates a workspace after verify-code
// when the email is in withWorkspace.
type recorder struct {
	*multica.Client
	base          string
	mu            sync.Mutex
	jwt           map[string]string // email -> last JWT
	pats          []multica.Token
	withWorkspace map[string]bool
}

func (r *recorder) VerifyCode(ctx context.Context, email, code string) (string, error) {
	jwt, err := r.Client.VerifyCode(ctx, email, code)
	if err != nil {
		return "", err
	}
	r.mu.Lock()
	r.jwt[email] = jwt
	create := r.withWorkspace[email]
	r.withWorkspace[email] = false
	r.mu.Unlock()
	if create {
		slug := fmt.Sprintf("mcp-contract-%d", time.Now().UnixNano())
		if err := postJSON(ctx, r.base+"/api/workspaces", jwt, map[string]string{"name": "MCP contract", "slug": slug}); err != nil {
			return "", err
		}
	}
	return jwt, nil
}

func (r *recorder) CreateToken(ctx context.Context, bearer, name string, days int) (multica.Token, error) {
	tok, err := r.Client.CreateToken(ctx, bearer, name, days)
	if err == nil {
		r.mu.Lock()
		r.pats = append(r.pats, tok)
		r.mu.Unlock()
	}
	return tok, err
}

func (r *recorder) lastPAT(t *testing.T) multica.Token {
	t.Helper()
	r.mu.Lock()
	defer r.mu.Unlock()
	if len(r.pats) == 0 {
		t.Fatal("no PAT")
	}
	return r.pats[len(r.pats)-1]
}

func postJSON(ctx context.Context, url, bearer string, body any) error {
	b, _ := json.Marshal(body)
	req, _ := http.NewRequestWithContext(ctx, http.MethodPost, url, bytes.NewReader(b))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+bearer)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode/100 != 2 {
		return fmt.Errorf("POST %s: %d", url, resp.StatusCode)
	}
	return nil
}

func TestContractLinkingFlow(t *testing.T) {
	base := os.Getenv("MULTICA_CONTRACT_URL")
	code := os.Getenv("MULTICA_CONTRACT_DEV_CODE")
	contractCommit := os.Getenv("MULTICA_CONTRACT_COMMIT")
	if base == "" || code == "" || contractCommit == "" {
		t.Skip("MULTICA_CONTRACT_URL, MULTICA_CONTRACT_DEV_CODE and MULTICA_CONTRACT_COMMIT are not set (use test/contract/run.sh)")
	}
	ctx := context.Background()

	// The expected version.
	resp, err := http.Get(base + "/health")
	if err != nil {
		t.Fatal(err)
	}
	health, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	if !strings.Contains(string(health), contractCommit) {
		t.Fatalf("Multica is not the expected version (commit %s): %s", contractCommit, health)
	}

	st, err := store.Open(ctx, store.DriverSQLite, filepath.Join(t.TempDir(), "l.db"), store.Options{})
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	kr, _ := keyring.ParseKeyring([]byte(`{"active":"k1","keys":{"k1":"` + b64key(1) + `"}}`))
	mac, _ := keyring.NewMAC(b64key(2))
	rec := &recorder{Client: multica.New(base, nil, "contract"), base: base,
		jwt: map[string]string{}, withWorkspace: map[string]bool{}}
	cfg := DefaultConfig()
	cfg.PerUserInterval = time.Millisecond // the local limiter is not under test
	svc := New(st, kr, mac, rec, slog.New(slog.DiscardHandler), cfg)

	run := fmt.Sprintf("%d", time.Now().UnixNano())
	email := func(who string) string { return "mcp-" + who + "-" + run + "@example.com" }
	link := func(t *testing.T, who string) error {
		t.Helper()
		id := ident(who, email(who))
		if _, err := svc.StartLink(ctx, id); err != nil {
			t.Fatalf("StartLink(%s): %v", who, err)
		}
		return svc.ConfirmCode(ctx, id, code)
	}
	listWS := func(who string) ([]multica.Workspace, error) {
		var ws []multica.Workspace
		err := svc.WithPAT(ctx, ident(who, email(who)), func(ctx context.Context, pat string) error {
			var err error
			ws, err = rec.ListWorkspaces(ctx, pat)
			return err
		})
		return ws, err
	}
	dead := func(t *testing.T, pat string) {
		t.Helper()
		if _, err := rec.Me(ctx, pat); multica.StatusOf(err) != 401 {
			t.Fatalf("the PAT is still valid: %v", err)
		}
	}

	t.Run("user without workspaces is rejected and the PAT is revoked", func(t *testing.T) {
		if err := link(t, "nows"); !errors.Is(err, ErrNoAccess) {
			t.Fatalf("err = %v", err)
		}
		dead(t, rec.lastPAT(t).Secret)
		if _, err := st.Get(ctx, testIssuer, "nows"); !errors.Is(err, store.ErrNotFound) {
			t.Fatal("a link was stored")
		}
	})

	rec.withWorkspace[email("ana")] = true
	rec.withWorkspace[email("revoked")] = true
	t.Run("user with a workspace links and lists", func(t *testing.T) {
		if err := link(t, "ana"); err != nil {
			t.Fatal(err)
		}
		ws, err := listWS("ana")
		if err != nil || len(ws) != 1 || ws[0].ID == "" || ws[0].Slug == "" {
			t.Fatalf("%v %+v", err, ws)
		}
		pat := rec.lastPAT(t)
		if d := time.Until(pat.ExpiresAt); d < 89*24*time.Hour || d > 91*24*time.Hour {
			t.Fatalf("the PAT expires at %v", pat.ExpiresAt)
		}
		exp, renewed, err := rec.RenewCurrentToken(ctx, pat.Secret)
		if err != nil || renewed || !exp.Equal(pat.ExpiresAt) {
			t.Fatalf("renew: %v %v %v", err, renewed, exp)
		}
	})

	t.Run("a 401 marks the link as invalid", func(t *testing.T) {
		if err := link(t, "revoked"); err != nil {
			t.Fatal(err)
		}
		pat := rec.lastPAT(t)
		if err := rec.RevokeToken(ctx, rec.jwt[email("revoked")], pat.ID); err != nil {
			t.Fatal(err)
		}
		if _, err := listWS("revoked"); !errors.Is(err, ErrLinkInvalid) {
			t.Fatalf("err = %v", err)
		}
		l, _ := st.Get(ctx, testIssuer, "revoked")
		if l.Status != store.StatusInvalid {
			t.Fatalf("status %v", l.Status)
		}
		if n, err := svc.Cleanup(ctx); err != nil || n != 1 {
			t.Fatalf("cleanup: %d %v", n, err)
		}
	})

	t.Run("a new link revokes the previous PAT", func(t *testing.T) {
		first := rec.lastPATFor(t, 1) // PAT of "ana"
		_ = st.SetStatus(ctx, testIssuer, "ana", store.StatusInvalid, time.Now())
		time.Sleep(61 * time.Second) // Multica: one code per email per minute
		if err := link(t, "ana"); err != nil {
			t.Fatal(err)
		}
		dead(t, first.Secret)
		if _, err := listWS("ana"); err != nil {
			t.Fatalf("the new link does not work: %v", err)
		}
	})

	t.Run("unlink revokes the PAT", func(t *testing.T) {
		pat := rec.lastPAT(t)
		if err := svc.Unlink(ctx, ident("ana", email("ana"))); err != nil {
			t.Fatal(err)
		}
		dead(t, pat.Secret)
	})
}

// lastPATFor returns the PAT number i (0-based) in creation order.
func (r *recorder) lastPATFor(t *testing.T, i int) multica.Token {
	t.Helper()
	r.mu.Lock()
	defer r.mu.Unlock()
	if len(r.pats) <= i {
		t.Fatal("no PAT")
	}
	return r.pats[i]
}
