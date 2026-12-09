package httpserver_test

import (
	"net/http"
	"slices"
	"strings"
	"testing"

	"github.com/Mikroways/multica-mcp/internal/httpserver"
	"github.com/Mikroways/multica-mcp/internal/oauth/oauthtest"
)

func TestResourceMetadataURL(t *testing.T) {
	got := httpserver.ResourceMetadataURL("https://mcp.example/mcp")
	if got != "https://mcp.example/.well-known/oauth-protected-resource/mcp" {
		t.Fatalf("got %q", got)
	}
}

func TestUnauthenticatedGets401WithResourceMetadata(t *testing.T) {
	e := newEnv(t)
	resp := e.rpc(t, "", "", initializeBody)
	if resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("status = %d", resp.StatusCode)
	}
	h := resp.Header.Get("WWW-Authenticate")
	want := `resource_metadata="https://mcp.example/.well-known/oauth-protected-resource/mcp"`
	if !strings.HasPrefix(h, "Bearer ") || !strings.Contains(h, want) {
		t.Fatalf("WWW-Authenticate = %q", h)
	}
}

func TestProtectedResourceMetadata(t *testing.T) {
	e := newEnv(t)
	for _, path := range []string{"/.well-known/oauth-protected-resource/mcp", "/.well-known/oauth-protected-resource"} {
		resp, err := http.Get(e.public.URL + path)
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("%s: status = %d", path, resp.StatusCode)
		}
		var md struct {
			Resource               string   `json:"resource"`
			AuthorizationServers   []string `json:"authorization_servers"`
			ScopesSupported        []string `json:"scopes_supported"`
			BearerMethodsSupported []string `json:"bearer_methods_supported"`
		}
		decode(t, resp.Body, &md)
		if md.Resource != resourceURL ||
			!slices.Equal(md.AuthorizationServers, []string{oauthtest.Issuer}) ||
			!slices.Equal(md.ScopesSupported, []string{"openid", "email", "multica-mcp"}) ||
			!slices.Equal(md.BearerMethodsSupported, []string{"header"}) {
			t.Fatalf("%s: metadata = %+v", path, md)
		}
	}
}

func TestRejectionsHTTP(t *testing.T) {
	e := newEnv(t)
	for _, tc := range rejectedTokens(e.signer) {
		t.Run(tc.name, func(t *testing.T) {
			resp := e.rpc(t, tc.token, "", initializeBody)
			if resp.StatusCode != tc.status {
				t.Fatalf("status = %d, want %d", resp.StatusCode, tc.status)
			}
			if tc.status == 401 && !strings.Contains(resp.Header.Get("WWW-Authenticate"), "resource_metadata=") {
				t.Fatalf("WWW-Authenticate = %q", resp.Header.Get("WWW-Authenticate"))
			}
		})
	}
}

func TestValidTokenInitializes(t *testing.T) {
	e := newEnv(t)
	resp := e.rpc(t, e.signer.Token("user-a", nil), "", initializeBody)
	if resp.StatusCode != http.StatusOK || resp.Header.Get("Mcp-Session-Id") == "" {
		t.Fatalf("status = %d, session = %q", resp.StatusCode, resp.Header.Get("Mcp-Session-Id"))
	}
}

func TestSessionOfOtherUser(t *testing.T) {
	e := newEnv(t)
	tokenA := e.signer.Token("user-a", nil)
	tokenB := e.signer.Token("user-b", nil)

	resp := e.rpc(t, tokenA, "", initializeBody)
	session := resp.Header.Get("Mcp-Session-Id")
	if resp.StatusCode != http.StatusOK || session == "" {
		t.Fatalf("initialize: status = %d, session = %q", resp.StatusCode, session)
	}
	readAll(t, resp.Body)

	if r := e.rpc(t, tokenB, session, toolsListBody); r.StatusCode != http.StatusForbidden {
		t.Fatalf("user B with session of A: status = %d, want 403", r.StatusCode)
	}
	if r := e.rpc(t, tokenA, session, toolsListBody); r.StatusCode != http.StatusOK {
		t.Fatalf("user A with own session: status = %d, want 200", r.StatusCode)
	}
}

func TestInternalEndpointsNotOnPublic(t *testing.T) {
	e := newEnv(t)
	for _, path := range []string{"/healthz", "/readyz", "/metrics"} {
		resp, err := http.Get(e.public.URL + path)
		if err != nil {
			t.Fatal(err)
		}
		resp.Body.Close()
		if resp.StatusCode != http.StatusNotFound {
			t.Errorf("public %s: status = %d, want 404", path, resp.StatusCode)
		}
		resp, err = http.Get(e.intern.URL + path)
		if err != nil {
			t.Fatal(err)
		}
		resp.Body.Close()
		if resp.StatusCode != http.StatusOK {
			t.Errorf("internal %s: status = %d, want 200", path, resp.StatusCode)
		}
	}
}

func TestMetricsCountRejections(t *testing.T) {
	e := newEnv(t)
	e.rpc(t, e.signer.Token("u", func(c map[string]any) { delete(c, "email_verified") }), "", initializeBody)
	resp, err := http.Get(e.intern.URL + "/metrics")
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	body := readAll(t, resp.Body)
	if !strings.Contains(body, `multica_mcp_auth_rejections_total{reason="email_not_verified"} 1`) {
		t.Fatalf("metrics:\n%s", body)
	}
}
