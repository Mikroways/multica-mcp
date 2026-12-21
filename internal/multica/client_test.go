package multica_test

import (
	"context"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/Mikroways/multica-mcp/internal/multica"
	"github.com/Mikroways/multica-mcp/internal/multica/multicatest"
)

const email = "ana.perez@example.com"

func setup(t *testing.T) (*multicatest.Server, *multica.Client) {
	t.Helper()
	f := multicatest.New(t)
	f.AddUser(email, multicatest.Workspace{ID: "ws-1", Name: "Acme", Slug: "acme", IssuePrefix: "MW"})
	return f, multica.New(f.URL(), &http.Client{Timeout: 5 * time.Second}, "test")
}

func TestFullFlow(t *testing.T) {
	f, c := setup(t)
	ctx := context.Background()
	if err := c.SendCode(ctx, email); err != nil {
		t.Fatal(err)
	}
	jwt, err := c.VerifyCode(ctx, email, f.Code(email))
	if err != nil || !strings.HasPrefix(jwt, "eyJ") {
		t.Fatalf("verify: %v", err)
	}
	tok, err := c.CreateToken(ctx, jwt, "Multica MCP", 90)
	if err != nil || !strings.HasPrefix(tok.Secret, "mul_") || tok.ID == "" {
		t.Fatalf("create token: %v %+v", err, tok.ID)
	}
	if d := time.Until(tok.ExpiresAt); d < 89*24*time.Hour || d > 91*24*time.Hour {
		t.Fatalf("expires at %v", tok.ExpiresAt)
	}
	me, err := c.Me(ctx, tok.Secret)
	if err != nil || me.Email != email || me.ID == "" {
		t.Fatalf("me: %v %+v", err, me)
	}
	ws, err := c.ListWorkspaces(ctx, tok.Secret)
	if err != nil || len(ws) != 1 || ws[0] != (multica.Workspace{ID: "ws-1", Name: "Acme", Slug: "acme", IssuePrefix: "MW"}) {
		t.Fatalf("workspaces: %v %+v", err, ws)
	}
	if err := c.RevokeToken(ctx, jwt, tok.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := c.Me(ctx, tok.Secret); multica.StatusOf(err) != http.StatusUnauthorized {
		t.Fatalf("after revoke: %v", err)
	}
}

func TestWrongCode(t *testing.T) {
	_, c := setup(t)
	ctx := context.Background()
	_ = c.SendCode(ctx, email)
	_, err := c.VerifyCode(ctx, email, "000000x")
	if multica.StatusOf(err) != http.StatusBadRequest {
		t.Fatalf("err = %v", err)
	}
}

func TestErrorHasNoBody(t *testing.T) {
	f, c := setup(t)
	c.WithRetryWait(time.Millisecond)
	for range 3 { // every attempt of the read fails
		f.FailNext("GET /api/me", 500, `{"error":"boom mul_0123456789 eyJabc.def.ghi ana.perez@example.com"}`)
	}
	_, err := c.Me(context.Background(), "mul_x")
	if multica.StatusOf(err) != 500 {
		t.Fatalf("err = %v", err)
	}
	for _, bad := range []string{"mul_", "eyJ", "@", "boom"} {
		if strings.Contains(err.Error(), bad) {
			t.Fatalf("error %q contains %q", err.Error(), bad)
		}
	}
	if err.Error() != "multica: GET /api/me: 500" {
		t.Fatalf("error = %q", err.Error())
	}
}

func TestErrorPathHasNoTokenID(t *testing.T) {
	f, c := setup(t)
	f.FailNext("DELETE /api/tokens/{id}", 503, "")
	err := c.RevokeToken(context.Background(), "mul_x", "tok-secret-id")
	if strings.Contains(err.Error(), "tok-secret-id") || !strings.Contains(err.Error(), "/api/tokens/{id}") {
		t.Fatalf("error = %q", err.Error())
	}
}

func TestTooManyRequests(t *testing.T) {
	f, c := setup(t)
	f.FailNext("POST /auth/send-code", 429, `{"error":"too many"}`)
	err := c.SendCode(context.Background(), email)
	var ae *multica.APIError
	if !asAPIError(err, &ae) || ae.Status != 429 {
		t.Fatalf("err = %v", err)
	}
}

func asAPIError(err error, target **multica.APIError) bool {
	ae, ok := err.(*multica.APIError)
	if ok {
		*target = ae
	}
	return ok
}

func TestRetryAfterHeader(t *testing.T) {
	srv := newRawServer(t, func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Retry-After", "30")
		w.WriteHeader(429)
	})
	c := multica.New(srv, http.DefaultClient, "test")
	err := c.SendCode(context.Background(), email)
	ae, ok := err.(*multica.APIError)
	if !ok || ae.RetryAfter != 30*time.Second {
		t.Fatalf("err = %#v", err)
	}
}

func TestRenew(t *testing.T) {
	f, c := setup(t)
	ctx := context.Background()
	_ = c.SendCode(ctx, email)
	jwt, _ := c.VerifyCode(ctx, email, f.Code(email))
	tok, _ := c.CreateToken(ctx, jwt, "Multica MCP", 90)
	exp, renewed, err := c.RenewCurrentToken(ctx, tok.Secret)
	if err != nil || renewed || !exp.Equal(tok.ExpiresAt) {
		t.Fatalf("far from expiry: %v %v %v", err, renewed, exp)
	}
	f.SetTokenExpiry(tok.Secret, time.Now().Add(3*24*time.Hour))
	exp, renewed, err = c.RenewCurrentToken(ctx, tok.Secret)
	if err != nil || !renewed || time.Until(exp) < 89*24*time.Hour {
		t.Fatalf("near expiry: %v %v %v", err, renewed, exp)
	}
}

func TestClientHeaders(t *testing.T) {
	f, c := setup(t)
	_, _ = c.ListWorkspaces(context.Background(), "mul_x")
	if f.Header("X-Client-Platform") != "multica-mcp" || f.Header("X-Client-Version") != "test" {
		t.Fatalf("headers: %q %q", f.Header("X-Client-Platform"), f.Header("X-Client-Version"))
	}
	if f.Header("Authorization") != "Bearer mul_x" {
		t.Fatal("no bearer")
	}
}

func TestBodyLimit(t *testing.T) {
	srv := newRawServer(t, func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`[{"id":"` + strings.Repeat("a", 2<<20) + `"}]`))
	})
	c := multica.New(srv, http.DefaultClient, "test")
	if _, err := c.ListWorkspaces(context.Background(), "mul_x"); err == nil {
		t.Fatal("a body of more than 1 MiB was accepted")
	}
}
