package linking

import (
	"bytes"
	"context"
	"errors"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/Mikroways/multica-mcp/internal/keyring"
	"github.com/Mikroways/multica-mcp/internal/multica"
	"github.com/Mikroways/multica-mcp/internal/store"
)

func TestEmailComesFromToken(t *testing.T) {
	e := newEnv(t)
	e.fake.AddUser(anaEmail, ws1)
	if _, err := e.svc.StartLink(context.Background(), ident("ana", anaEmail)); err != nil {
		t.Fatal(err)
	}
	if got := e.fake.SentTo(); len(got) != 1 || got[0] != anaEmail {
		t.Fatalf("send-code to %v", got)
	}
	// No method of the service takes an email parameter: the email comes
	// only from oauth.Identity.
	for _, m := range methodsWithIdentity {
		meth, ok := reflect.TypeOf(e.svc).MethodByName(m)
		if !ok {
			t.Fatalf("no method %s", m)
		}
		for i := 2; i < meth.Type.NumIn(); i++ { // 0 = receiver, 1 = context
			if in := meth.Type.In(i); in.Kind() == reflect.String && m != "ConfirmCode" {
				t.Fatalf("%s has a string parameter", m)
			}
		}
	}
}

func TestConfirmStoresEncryptedLink(t *testing.T) {
	e := newEnv(t)
	e.fake.AddUser(anaEmail, ws1)
	id := ident("ana", anaEmail)
	e.link(t, id)
	pat := e.lastPAT(t)
	l, err := e.st.Get(context.Background(), testIssuer, "ana")
	if err != nil {
		t.Fatal(err)
	}
	if l.Status != store.StatusActive || l.KeyID != "k1" || l.MulticaUserID == "" {
		t.Fatalf("link %+v", l)
	}
	for _, secret := range append(e.fake.JWTs(), pat, e.fake.TokenID(pat), anaEmail) {
		for _, col := range [][]byte{l.PATCiphertext, l.PATIDCiphertext, l.EmailHMAC, []byte(l.MulticaUserID), []byte(l.DefaultWorkspaceID)} {
			if bytes.Contains(col, []byte(secret)) {
				t.Fatalf("a column contains a secret in clear")
			}
		}
	}
	if !bytes.Equal(l.EmailHMAC, e.mac.Sum(anaEmail)) {
		t.Fatal("email HMAC")
	}
	if d := l.PATExpiresAt.Sub(time.Now()); d < 89*24*time.Hour || d > 91*24*time.Hour {
		t.Fatalf("PAT expires at %v", l.PATExpiresAt)
	}
	got, err := e.kr.Open(l.KeyID, keyring.AAD{Issuer: testIssuer, Subject: "ana", Column: ColumnPAT}, l.PATCiphertext)
	if err != nil || string(got) != pat {
		t.Fatal("the stored PAT does not decrypt to the issued PAT")
	}
	if l.DefaultWorkspaceID != "ws-1" {
		t.Fatalf("default workspace %q", l.DefaultWorkspaceID)
	}
	st, _ := e.svc.Status(context.Background(), id)
	if st != StateActive {
		t.Fatalf("state %v", st)
	}
}

func TestNoWorkspacesRejectsAndRevokes(t *testing.T) {
	e := newEnv(t)
	e.fake.AddUser(anaEmail) // no workspaces
	id := ident("ana", anaEmail)
	_, _ = e.svc.StartLink(context.Background(), id)
	err := e.svc.ConfirmCode(context.Background(), id, e.fake.Code(anaEmail))
	if !errors.Is(err, ErrNoAccess) {
		t.Fatalf("err = %v", err)
	}
	if e.fake.TokenValid(e.lastPAT(t)) {
		t.Fatal("PAT not revoked")
	}
	if _, err := e.st.Get(context.Background(), testIssuer, "ana"); !errors.Is(err, store.ErrNotFound) {
		t.Fatal("a link was stored")
	}
}

func TestEmailMismatchRejectsAndRevokes(t *testing.T) {
	e := newEnv(t)
	e.fake.AddUser(anaEmail, ws1)
	e.fake.SetMeEmail(anaEmail, "otra@example.com")
	id := ident("ana", anaEmail)
	_, _ = e.svc.StartLink(context.Background(), id)
	err := e.svc.ConfirmCode(context.Background(), id, e.fake.Code(anaEmail))
	if !errors.Is(err, ErrNoAccess) {
		t.Fatalf("err = %v", err)
	}
	if e.fake.TokenValid(e.lastPAT(t)) {
		t.Fatal("PAT not revoked")
	}
	if _, err := e.st.Get(context.Background(), testIssuer, "ana"); !errors.Is(err, store.ErrNotFound) {
		t.Fatal("a link was stored")
	}
}

func TestEmailCaseIsIgnored(t *testing.T) {
	e := newEnv(t)
	e.fake.AddUser(anaEmail, ws1)
	e.fake.SetMeEmail(anaEmail, "Ana.Perez@Example.com")
	e.link(t, ident("ana", anaEmail))
}

func TestRelinkRevokesPrevious(t *testing.T) {
	e := newEnv(t)
	e.fake.AddUser(anaEmail, ws1)
	id := ident("ana", anaEmail)
	e.link(t, id)
	first := e.lastPAT(t)
	// The link becomes invalid (for example after a 401), then the user links again.
	_ = e.st.SetStatus(context.Background(), testIssuer, "ana", store.StatusInvalid, time.Now())
	e.link(t, id)
	second := e.lastPAT(t)
	if first == second || e.fake.TokenValid(first) || !e.fake.TokenValid(second) {
		t.Fatal("the previous PAT is still valid, or the new one is not")
	}
	l, _ := e.st.Get(context.Background(), testIssuer, "ana")
	got, _ := e.kr.Open(l.KeyID, keyring.AAD{Issuer: testIssuer, Subject: "ana", Column: ColumnPAT}, l.PATCiphertext)
	if string(got) != second || l.Status != store.StatusActive {
		t.Fatal("the row does not have the new PAT")
	}
}

func TestRelinkWhenOldRowUndecryptable(t *testing.T) {
	e := newEnv(t)
	e.fake.AddUser(anaEmail, ws1)
	id := ident("ana", anaEmail)
	e.link(t, id)
	l, _ := e.st.Get(context.Background(), testIssuer, "ana")
	l.KeyID, l.Status = "gone", store.StatusInvalid
	_ = e.st.Put(context.Background(), l)
	e.link(t, id)
	l, _ = e.st.Get(context.Background(), testIssuer, "ana")
	if l.KeyID != "k1" || l.Status != store.StatusActive {
		t.Fatalf("link %+v", l)
	}
}

func TestAlreadyLinked(t *testing.T) {
	e := newEnv(t)
	e.fake.AddUser(anaEmail, ws1)
	id := ident("ana", anaEmail)
	e.link(t, id)
	calls := e.fake.Calls("POST /auth/send-code")
	already, err := e.svc.StartLink(context.Background(), id)
	if err != nil || !already || e.fake.Calls("POST /auth/send-code") != calls {
		t.Fatalf("already=%v err=%v", already, err)
	}
}

func TestPerUserLimit(t *testing.T) {
	e := newEnv(t)
	e.fake.AddUser(anaEmail, ws1)
	id := ident("ana", anaEmail)
	if _, err := e.svc.StartLink(context.Background(), id); err != nil {
		t.Fatal(err)
	}
	e.clock.add(30 * time.Second)
	_, err := e.svc.StartLink(context.Background(), id)
	var rl *RateLimitError
	if !errors.Is(err, ErrRateLimited) || !errors.As(err, &rl) || rl.RetryAfter <= 0 || rl.RetryAfter > 30*time.Second {
		t.Fatalf("err = %v", err)
	}
	if e.fake.Calls("POST /auth/send-code") != 1 {
		t.Fatal("the limited call reached Multica")
	}
	e.clock.add(31 * time.Second)
	e.fake.Advance(61 * time.Second)
	if _, err := e.svc.StartLink(context.Background(), id); err != nil {
		t.Fatalf("after 61 s: %v", err)
	}
}

func TestGlobalLimit(t *testing.T) {
	e := newEnv(t)
	for i := range 5 {
		email := string(rune('a'+i)) + "@example.com"
		e.fake.AddUser(email, ws1)
		_, err := e.svc.StartLink(context.Background(), ident(email, email))
		if i < 4 && err != nil {
			t.Fatalf("send %d: %v", i+1, err)
		}
		if i == 4 && !errors.Is(err, ErrRateLimited) {
			t.Fatalf("send 5: err = %v", err)
		}
	}
	if e.fake.Calls("POST /auth/send-code") != 4 {
		t.Fatal("the limited call reached Multica")
	}
	e.clock.add(61 * time.Second)
	if _, err := e.svc.StartLink(context.Background(), ident("e@example.com", "e@example.com")); err != nil {
		t.Fatalf("after a minute: %v", err)
	}
}

func TestMultica429(t *testing.T) {
	e := newEnv(t)
	e.fake.AddUser(anaEmail, ws1)
	e.fake.FailNext("POST /auth/send-code", 429, `{"error":"too many"}`)
	if _, err := e.svc.StartLink(context.Background(), ident("ana", anaEmail)); !errors.Is(err, ErrRateLimited) {
		t.Fatalf("err = %v", err)
	}
}

func TestUnknownAccount403(t *testing.T) {
	e := newEnv(t) // the fake has no user: sign-up is closed
	if _, err := e.svc.StartLink(context.Background(), ident("x", "x@example.com")); !errors.Is(err, ErrNoAccount) {
		t.Fatalf("err = %v", err)
	}
}

func TestMulticaDownOnSend(t *testing.T) {
	e := newEnv(t)
	e.fake.AddUser(anaEmail, ws1)
	e.fake.FailNext("POST /auth/send-code", 502, "")
	if _, err := e.svc.StartLink(context.Background(), ident("ana", anaEmail)); !errors.Is(err, ErrUnavailable) {
		t.Fatalf("err = %v", err)
	}
}

func TestCodeFormat(t *testing.T) {
	e := newEnv(t)
	e.fake.AddUser(anaEmail, ws1)
	id := ident("ana", anaEmail)
	for _, bad := range []string{"", "12345", "1234567", "abcdef", "12345x"} {
		if err := e.svc.ConfirmCode(context.Background(), id, bad); !errors.Is(err, ErrBadCodeFormat) {
			t.Fatalf("%q: err = %v", bad, err)
		}
	}
	if e.fake.Calls("POST /auth/verify-code") != 0 {
		t.Fatal("a bad code reached Multica")
	}
	_, _ = e.svc.StartLink(context.Background(), id)
	code := e.fake.Code(anaEmail)
	wrong := "000000"
	if code == wrong {
		wrong = "111111"
	}
	if err := e.svc.ConfirmCode(context.Background(), id, wrong); !errors.Is(err, ErrWrongCode) {
		t.Fatalf("wrong code: err = %v", err)
	}
	spoken := code[:3] + " " + code[3:]
	if err := e.svc.ConfirmCode(context.Background(), id, spoken); err != nil {
		t.Fatalf("%q: %v", spoken, err)
	}
}

func TestCodeWithDashes(t *testing.T) {
	e := newEnv(t)
	e.fake.AddUser(anaEmail, ws1)
	id := ident("ana", anaEmail)
	_, _ = e.svc.StartLink(context.Background(), id)
	code := e.fake.Code(anaEmail)
	if err := e.svc.ConfirmCode(context.Background(), id, code[:3]+"-"+code[3:]); err != nil {
		t.Fatal(err)
	}
}

func TestLogsHaveNoSecrets(t *testing.T) {
	e := newEnv(t)
	e.fake.AddUser(anaEmail) // rejection path
	id := ident("ana", anaEmail)
	_, _ = e.svc.StartLink(context.Background(), id)
	code := e.fake.Code(anaEmail)
	_ = e.svc.ConfirmCode(context.Background(), id, code)
	logs := e.logs.String()
	for _, s := range append(e.fake.JWTs(), append(e.fake.PATs(), code, anaEmail)...) {
		if strings.Contains(logs, s) {
			t.Fatal("the log contains a secret")
		}
	}
	if !strings.Contains(logs, "no_workspaces") {
		t.Fatalf("the log does not have the reason: %s", logs)
	}
}

// methodsWithIdentity are the methods that take an oauth.Identity.
var methodsWithIdentity = []string{"StartLink", "ConfirmCode", "Status", "Unlink", "WithPAT"}

// cancelAfterCreate cancels the request context right after CreateToken,
// as a client that closes the connection.
type cancelAfterCreate struct {
	Multica
	cancel context.CancelFunc
}

func (c cancelAfterCreate) CreateToken(ctx context.Context, jwt, name string, days int) (multica.Token, error) {
	tok, err := c.Multica.CreateToken(ctx, jwt, name, days)
	c.cancel()
	return tok, err
}

// Final review I2: a cancelled confirmar_codigo must not leave a valid PAT in Multica.
func TestCancelAfterCreateTokenRevokesThePAT(t *testing.T) {
	e := newEnv(t)
	e.fake.AddUser(anaEmail, ws1)
	id := ident("ana", anaEmail)
	e.fake.Advance(61 * time.Second)
	if _, err := e.svc.StartLink(context.Background(), id); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	e.svc.mc = cancelAfterCreate{Multica: e.svc.mc, cancel: cancel}
	if err := e.svc.ConfirmCode(ctx, id, e.fake.Code(anaEmail)); err == nil {
		t.Fatal("ConfirmCode succeeded with a cancelled context")
	}
	if pat := e.lastPAT(t); e.fake.TokenValid(pat) {
		t.Fatal("the PAT is still valid in Multica")
	}
}
