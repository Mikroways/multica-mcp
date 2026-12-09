package oauth_test

import (
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/modelcontextprotocol/go-sdk/auth"

	"github.com/Mikroways/multica-mcp/internal/oauth"
	"github.com/Mikroways/multica-mcp/internal/oauth/oauthtest"
)

// authorizeChain is RequireBearerToken (with the real Verifier) + RequireAuthorized.
func authorizeChain(t *testing.T, s *oauthtest.Signer, rejected *[]string) http.Handler {
	t.Helper()
	ok := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { io.WriteString(w, "ok") })
	onReject := func(_ *http.Request, reason string) { *rejected = append(*rejected, reason) }
	h := oauth.RequireAuthorized(oauthtest.Group, onReject)(ok)
	return auth.RequireBearerToken(newVerifier(t, s).Verify, nil)(h)
}

func call(h http.Handler, token string) *httptest.ResponseRecorder {
	req := httptest.NewRequest(http.MethodPost, "/mcp", nil)
	req.Header.Set("Authorization", "Bearer "+token)
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	return rec
}

func TestAuthorization(t *testing.T) {
	cases := []struct {
		name   string
		mutate func(map[string]any)
		status int
		body   string
		reason string
	}{
		{"without email_verified", func(c map[string]any) { delete(c, "email_verified") },
			403, "Tu email no está verificado en Keycloak.", "email_not_verified"},
		{"email_verified false", func(c map[string]any) { c["email_verified"] = false },
			403, "Tu email no está verificado en Keycloak.", "email_not_verified"},
		{"email_verified as string", func(c map[string]any) { c["email_verified"] = "true" },
			403, "Tu email no está verificado en Keycloak.", "email_not_verified"},
		{"without email", func(c map[string]any) { delete(c, "email") },
			403, "Tu email no está verificado en Keycloak.", "email_not_verified"},
		{"without group", func(c map[string]any) { c["groups"] = []string{"otro"} },
			403, "No estás en el grupo multica-mcp-users.", "missing_group"},
		{"without groups claim", func(c map[string]any) { delete(c, "groups") },
			403, "No estás en el grupo multica-mcp-users.", "missing_group"},
		{"subgroup path", func(c map[string]any) { c["groups"] = []string{"/otro/multica-mcp-users"} },
			403, "No estás en el grupo multica-mcp-users.", "missing_group"},
		{"group with leading slash", func(c map[string]any) { c["groups"] = []string{"/multica-mcp-users"} },
			200, "ok", ""},
		{"group plain", nil, 200, "ok", ""},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			s := oauthtest.NewSigner()
			var rejected []string
			rec := call(authorizeChain(t, s, &rejected), s.Token("user-a", tc.mutate))
			if rec.Code != tc.status {
				t.Fatalf("status = %d, want %d (%s)", rec.Code, tc.status, rec.Body)
			}
			if !strings.Contains(rec.Body.String(), tc.body) {
				t.Fatalf("body = %q, want %q", rec.Body, tc.body)
			}
			if tc.reason != "" && (len(rejected) != 1 || rejected[0] != tc.reason) {
				t.Fatalf("rejected = %v, want [%s]", rejected, tc.reason)
			}
		})
	}
}

func TestAuthorizationWithoutTokenInfo(t *testing.T) {
	var rejected []string
	h := oauth.RequireAuthorized(oauthtest.Group, func(_ *http.Request, r string) { rejected = append(rejected, r) })(
		http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { t.Fatal("handler reached") }))
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/mcp", nil))
	if rec.Code != http.StatusForbidden || len(rejected) != 1 || rejected[0] != "no_identity" {
		t.Fatalf("status = %d, rejected = %v", rec.Code, rejected)
	}
}
