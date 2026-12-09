package linking

import (
	"context"
	"errors"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Mikroways/multica-mcp/internal/keyring"
	"github.com/Mikroways/multica-mcp/internal/multica"
	"github.com/Mikroways/multica-mcp/internal/store"
)

// listWS is a tool body: it lists the workspaces with the PAT.
func (e *env) listWS(id string) ([]multica.Workspace, error) {
	var out []multica.Workspace
	err := e.svc.WithPAT(context.Background(), ident(id, anaEmail), func(ctx context.Context, pat string) error {
		var err error
		out, err = multica.New(e.fake.URL(), nil, "test").ListWorkspaces(ctx, pat)
		return err
	})
	return out, err
}

func linked(t *testing.T) *env {
	t.Helper()
	e := newEnv(t)
	e.fake.AddUser(anaEmail, ws1)
	e.link(t, ident("ana", anaEmail))
	return e
}

func TestWithPATGivesThePAT(t *testing.T) {
	e := linked(t)
	ws, err := e.listWS("ana")
	if err != nil || len(ws) != 1 || ws[0].ID != "ws-1" {
		t.Fatalf("%v %+v", err, ws)
	}
}

func TestWithPATNotLinked(t *testing.T) {
	e := newEnv(t)
	if _, err := e.listWS("nadie"); !errors.Is(err, ErrNotLinked) {
		t.Fatalf("err = %v", err)
	}
}

func TestUnauthorizedMarksInvalid(t *testing.T) {
	e := linked(t)
	e.fake.Revoke(e.lastPAT(t))
	if _, err := e.listWS("ana"); !errors.Is(err, ErrLinkInvalid) {
		t.Fatalf("err = %v", err)
	}
	l, err := e.st.Get(context.Background(), testIssuer, "ana")
	if err != nil || l.Status != store.StatusInvalid {
		t.Fatalf("row %v %+v", err, l.Status)
	}
	if st, _ := e.svc.Status(context.Background(), ident("ana", anaEmail)); st != StateInvalid {
		t.Fatalf("state %v", st)
	}
	// The next call does not reach Multica.
	calls := e.fake.Calls("GET /api/workspaces")
	if _, err := e.listWS("ana"); !errors.Is(err, ErrLinkInvalid) || e.fake.Calls("GET /api/workspaces") != calls {
		t.Fatalf("err = %v", err)
	}
}

func TestForbiddenKeepsLink(t *testing.T) {
	e := linked(t)
	e.fake.FailNext("GET /api/workspaces", 403, `{"error":"forbidden"}`)
	if _, err := e.listWS("ana"); multica.StatusOf(err) != 403 {
		t.Fatalf("err = %v", err)
	}
	l, _ := e.st.Get(context.Background(), testIssuer, "ana")
	if l.Status != store.StatusActive {
		t.Fatal("a 403 changed the link")
	}
}

func TestEmailChangedMarksInvalid(t *testing.T) {
	e := linked(t)
	called := false
	err := e.svc.WithPAT(context.Background(), ident("ana", "otra@example.com"), func(context.Context, string) error {
		called = true
		return nil
	})
	if !errors.Is(err, ErrLinkInvalid) || called {
		t.Fatalf("err = %v called = %v", err, called)
	}
	l, _ := e.st.Get(context.Background(), testIssuer, "ana")
	if l.Status != store.StatusInvalid {
		t.Fatal("the link is still active")
	}
	if !strings.Contains(e.logs.String(), "email_changed") {
		t.Fatal("no reason in the log")
	}
}

// Security review N-c (docs/deploy.md): a new email_hmac_key makes every
// link invalid, and the user links again. The relink revokes the old PAT.
func TestNewEmailHMACKeyInvalidatesLinks(t *testing.T) {
	e := linked(t)
	old := e.lastPAT(t)
	e.mac, _ = keyring.NewMAC(b64key(98))
	e.svc = e.service(e.kr)
	if _, err := e.listWS("ana"); !errors.Is(err, ErrLinkInvalid) {
		t.Fatalf("err = %v", err)
	}
	if !strings.Contains(e.logs.String(), "email_changed") {
		t.Fatal("no reason in the log")
	}
	e.link(t, ident("ana", anaEmail))
	if e.fake.TokenValid(old) {
		t.Fatal("the old PAT is still valid")
	}
	if _, err := e.listWS("ana"); err != nil {
		t.Fatalf("after relink: %v", err)
	}
}

// Final review I3: a key that this pod does not have yet (rotation without
// restart, rolling update) is a configuration fault, not a bad link.
func TestUnknownKeyKeepsLink(t *testing.T) {
	e := linked(t)
	l, _ := e.st.Get(context.Background(), testIssuer, "ana")
	l.KeyID = "gone"
	_ = e.st.Put(context.Background(), l)
	if _, err := e.listWS("ana"); !errors.Is(err, ErrKeyUnavailable) {
		t.Fatalf("err = %v", err)
	}
	l, _ = e.st.Get(context.Background(), testIssuer, "ana")
	if l.Status != store.StatusActive {
		t.Fatal("the link was invalidated")
	}
	if !strings.Contains(e.logs.String(), "unknown_key") {
		t.Fatal("no reason in the log")
	}
}

func TestTamperedCiphertextMarksInvalid(t *testing.T) {
	e := linked(t)
	l, _ := e.st.Get(context.Background(), testIssuer, "ana")
	l.PATCiphertext[len(l.PATCiphertext)-1] ^= 1
	_ = e.st.Put(context.Background(), l)
	if _, err := e.listWS("ana"); !errors.Is(err, ErrLinkInvalid) {
		t.Fatalf("err = %v", err)
	}
	l, _ = e.st.Get(context.Background(), testIssuer, "ana")
	if l.Status != store.StatusInvalid {
		t.Fatal("the link is still active")
	}
}

func TestRenewNearExpiry(t *testing.T) {
	e := linked(t)
	pat := e.lastPAT(t)
	calls := e.fake.Calls("POST /api/tokens/current/renew")
	if _, err := e.listWS("ana"); err != nil {
		t.Fatal(err)
	}
	if e.fake.Calls("POST /api/tokens/current/renew") != calls {
		t.Fatal("renewed a PAT with 90 days left")
	}
	near := time.Now().Add(3 * 24 * time.Hour).UTC().Truncate(time.Second)
	e.fake.SetTokenExpiry(pat, near)
	_ = e.st.SetPATExpiry(context.Background(), testIssuer, "ana", near, time.Now())
	if _, err := e.listWS("ana"); err != nil {
		t.Fatal(err)
	}
	if e.fake.Calls("POST /api/tokens/current/renew") != calls+1 {
		t.Fatal("did not renew")
	}
	l, _ := e.st.Get(context.Background(), testIssuer, "ana")
	if d := e.fake.TokenExpiry(pat).Sub(l.PATExpiresAt); d < 0 || d >= time.Second || time.Until(l.PATExpiresAt) < 89*24*time.Hour {
		t.Fatalf("stored expiry %v, Multica %v", l.PATExpiresAt, e.fake.TokenExpiry(pat))
	}
}

func TestTouchUpdatesLastUsed(t *testing.T) {
	e := linked(t)
	e.clock.add(2 * time.Hour)
	if _, err := e.listWS("ana"); err != nil {
		t.Fatal(err)
	}
	l, _ := e.st.Get(context.Background(), testIssuer, "ana")
	if l.LastUsedAt.Before(e.clock.now().Add(-time.Second)) {
		t.Fatalf("last used %v", l.LastUsedAt)
	}
}

func TestUnlinkRevokesAndDeletes(t *testing.T) {
	e := linked(t)
	pat := e.lastPAT(t)
	if err := e.svc.Unlink(context.Background(), ident("ana", anaEmail)); err != nil {
		t.Fatal(err)
	}
	if e.fake.TokenValid(pat) {
		t.Fatal("PAT not revoked")
	}
	if _, err := e.st.Get(context.Background(), testIssuer, "ana"); !errors.Is(err, store.ErrNotFound) {
		t.Fatal("row not deleted")
	}
}

func TestUnlinkKeepsRowWhenMulticaDown(t *testing.T) {
	e := linked(t)
	e.fake.FailNext("DELETE /api/tokens/{id}", 503, "")
	if err := e.svc.Unlink(context.Background(), ident("ana", anaEmail)); !errors.Is(err, ErrUnavailable) {
		t.Fatalf("err = %v", err)
	}
	if _, err := e.st.Get(context.Background(), testIssuer, "ana"); err != nil {
		t.Fatal("row deleted while the PAT is still valid")
	}
}

func TestUnlinkAlreadyRevoked(t *testing.T) {
	e := linked(t)
	e.fake.Revoke(e.lastPAT(t))
	if err := e.svc.Unlink(context.Background(), ident("ana", anaEmail)); err != nil {
		t.Fatal(err)
	}
	if _, err := e.st.Get(context.Background(), testIssuer, "ana"); !errors.Is(err, store.ErrNotFound) {
		t.Fatal("row not deleted")
	}
}

// Security review B-1: a key that this process does not have is a
// configuration fault. Unlink keeps the row, so the PAT can still be revoked
// when the key is back.
func TestUnlinkUnknownKeyKeepsRow(t *testing.T) {
	e := linked(t)
	pat := e.lastPAT(t)
	l, _ := e.st.Get(context.Background(), testIssuer, "ana")
	l.KeyID = "gone"
	_ = e.st.Put(context.Background(), l)
	if err := e.svc.Unlink(context.Background(), ident("ana", anaEmail)); !errors.Is(err, ErrKeyUnavailable) {
		t.Fatalf("err = %v", err)
	}
	if _, err := e.st.Get(context.Background(), testIssuer, "ana"); err != nil {
		t.Fatal("row deleted while the key is missing")
	}
	if !e.fake.TokenValid(pat) {
		t.Fatal("the PAT changed")
	}
	if !strings.Contains(e.logs.String(), "unknown_key") {
		t.Fatal("no reason in the log")
	}
}

// A row that does not decrypt with a known key is bad: Unlink deletes it.
func TestUnlinkUndecryptable(t *testing.T) {
	e := linked(t)
	l, _ := e.st.Get(context.Background(), testIssuer, "ana")
	l.PATCiphertext[len(l.PATCiphertext)-1] ^= 1
	_ = e.st.Put(context.Background(), l)
	if err := e.svc.Unlink(context.Background(), ident("ana", anaEmail)); !errors.Is(err, ErrPATNotRevoked) {
		t.Fatalf("err = %v", err)
	}
	if _, err := e.st.Get(context.Background(), testIssuer, "ana"); !errors.Is(err, store.ErrNotFound) {
		t.Fatal("row not deleted")
	}
}

func TestUnlinkNotLinked(t *testing.T) {
	e := newEnv(t)
	if err := e.svc.Unlink(context.Background(), ident("nadie", anaEmail)); !errors.Is(err, ErrNotLinked) {
		t.Fatalf("err = %v", err)
	}
}

func TestCleanup(t *testing.T) {
	e := newEnv(t)
	for _, u := range []string{"inv", "old", "new"} {
		e.fake.AddUser(u+"@example.com", ws1)
		e.link(t, ident(u, u+"@example.com"))
	}
	pats := e.fake.PATs()
	ctx := context.Background()
	_ = e.st.SetStatus(ctx, testIssuer, "inv", store.StatusInvalid, time.Now())
	_ = e.st.Touch(ctx, testIssuer, "old", e.clock.now().Add(-91*24*time.Hour))
	n, err := e.svc.Cleanup(ctx)
	if err != nil || n != 2 {
		t.Fatalf("removed %d, err %v", n, err)
	}
	if e.fake.TokenValid(pats[0]) || e.fake.TokenValid(pats[1]) || !e.fake.TokenValid(pats[2]) {
		t.Fatal("wrong PATs revoked")
	}
	if _, err := e.st.Get(ctx, testIssuer, "new"); err != nil {
		t.Fatal("the recent link was removed")
	}
	// A failure in Multica keeps the row for the next run.
	_ = e.st.SetStatus(ctx, testIssuer, "new", store.StatusInvalid, time.Now())
	e.fake.FailNext("DELETE /api/tokens/{id}", 503, "")
	if n, err := e.svc.Cleanup(ctx); err == nil || n != 0 {
		t.Fatalf("removed %d, err %v", n, err)
	}
	if _, err := e.st.Get(ctx, testIssuer, "new"); err != nil {
		t.Fatal("row removed while Multica was down")
	}
}

// Security review B-1: Cleanup keeps a row with a key that this process
// does not have, and deletes a row that does not decrypt with a known key.
func TestCleanupUnknownKeyKeepsRow(t *testing.T) {
	e := newEnv(t)
	for _, u := range []string{"nokey", "bad"} {
		e.fake.AddUser(u+"@example.com", ws1)
		e.link(t, ident(u, u+"@example.com"))
	}
	ctx := context.Background()
	l, _ := e.st.Get(ctx, testIssuer, "nokey")
	l.KeyID = "gone"
	l.Status = store.StatusInvalid
	_ = e.st.Put(ctx, l)
	l, _ = e.st.Get(ctx, testIssuer, "bad")
	l.PATCiphertext[len(l.PATCiphertext)-1] ^= 1
	l.Status = store.StatusInvalid
	_ = e.st.Put(ctx, l)

	n, err := e.svc.Cleanup(ctx)
	if err == nil || n != 1 {
		t.Fatalf("removed %d, err %v", n, err)
	}
	if _, err := e.st.Get(ctx, testIssuer, "nokey"); err != nil {
		t.Fatal("row deleted while the key is missing")
	}
	if _, err := e.st.Get(ctx, testIssuer, "bad"); !errors.Is(err, store.ErrNotFound) {
		t.Fatal("undecryptable row not deleted")
	}
}

func TestRekey(t *testing.T) {
	e := linked(t) // encrypted with k1
	pat := e.lastPAT(t)
	e.svc = e.service(ring(t, "k2", "k1", "k2"))
	n, err := e.svc.Rekey(context.Background())
	if err != nil || n != 1 {
		t.Fatalf("updated %d, err %v", n, err)
	}
	l, _ := e.st.Get(context.Background(), testIssuer, "ana")
	if l.KeyID != "k2" {
		t.Fatalf("key %q", l.KeyID)
	}
	// Only k2 now: the PAT still decrypts.
	e.svc = e.service(ring(t, "k2", "zz", "k2"))
	got, err := e.svc.open(l, ColumnPAT)
	if err != nil || got != pat {
		t.Fatal("the PAT does not decrypt with the new key")
	}
	if n, err := e.svc.Rekey(context.Background()); err != nil || n != 0 {
		t.Fatalf("second run: %d %v", n, err)
	}
}

func TestReadWithOldKeyReencrypts(t *testing.T) {
	e := linked(t)
	e.svc = e.service(ring(t, "k2", "k1", "k2"))
	if _, err := e.listWS("ana"); err != nil {
		t.Fatal(err)
	}
	l, _ := e.st.Get(context.Background(), testIssuer, "ana")
	if l.KeyID != "k2" {
		t.Fatalf("key %q", l.KeyID)
	}
}

// hookedMultica runs before once, before the first RevokeToken.
// before can call RevokeToken again: the flag is set first.
type hookedMultica struct {
	Multica
	done   atomic.Bool
	before func()
}

func (h *hookedMultica) RevokeToken(ctx context.Context, bearer, id string) error {
	if h.done.CompareAndSwap(false, true) {
		h.before()
	}
	return h.Multica.RevokeToken(ctx, bearer, id)
}

// Final review I1: a re-link between ListStale and Delete must survive the cleanup.
func TestCleanupKeepsALinkMadeDuringTheRun(t *testing.T) {
	e := linked(t)
	ctx := context.Background()
	id := ident("ana", anaEmail)
	_ = e.st.SetStatus(ctx, testIssuer, "ana", store.StatusInvalid, time.Now())
	hooked := &hookedMultica{Multica: e.svc.mc}
	hooked.before = func() { e.link(t, id) } // the user links again while the job runs
	e.svc.mc = hooked
	if _, err := e.svc.Cleanup(ctx); err != nil {
		t.Fatal(err)
	}
	l, err := e.st.Get(ctx, testIssuer, "ana")
	if err != nil || l.Status != store.StatusActive {
		t.Fatalf("the new link was removed: %v", err)
	}
	if !e.fake.TokenValid(e.lastPAT(t)) {
		t.Fatal("the new PAT was revoked")
	}
}

// Final review I1: invalidating an old version of a row must not touch a newer one.
func TestInvalidateDoesNotTouchANewerLink(t *testing.T) {
	e := linked(t)
	ctx := context.Background()
	old, _ := e.st.Get(ctx, testIssuer, "ana")
	_ = e.st.SetStatus(ctx, testIssuer, "ana", store.StatusInvalid, time.Now())
	e.link(t, ident("ana", anaEmail)) // newer row
	if err := e.svc.invalidate(ctx, old, "multica_401"); err == nil || !errors.Is(err, ErrLinkInvalid) {
		t.Fatalf("err = %v", err)
	}
	l, _ := e.st.Get(ctx, testIssuer, "ana")
	if l.Status != store.StatusActive {
		t.Fatal("the newer link was invalidated")
	}
}

// I1 follow-up: after WithPAT re-encrypts the row, a 401 must still invalidate it.
func TestUnauthorizedAfterReencryptMarksInvalid(t *testing.T) {
	e := linked(t)
	e.svc = e.service(ring(t, "k2", "k1", "k2"))
	e.fake.Revoke(e.lastPAT(t))
	if _, err := e.listWS("ana"); !errors.Is(err, ErrLinkInvalid) {
		t.Fatalf("err = %v", err)
	}
	l, _ := e.st.Get(context.Background(), testIssuer, "ana")
	if l.KeyID != "k2" || l.Status != store.StatusInvalid {
		t.Fatalf("key %q status %q", l.KeyID, l.Status)
	}
}
