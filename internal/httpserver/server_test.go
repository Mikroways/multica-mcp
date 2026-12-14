package httpserver_test

import (
	"context"
	"fmt"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/auth"
	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/prometheus/client_golang/prometheus"

	"github.com/Mikroways/multica-mcp/internal/httpserver"
	"github.com/Mikroways/multica-mcp/internal/logging"
	"github.com/Mikroways/multica-mcp/internal/oauth"
	"github.com/Mikroways/multica-mcp/internal/oauth/oauthtest"
)

func TestResourceMetadataURL(t *testing.T) {
	got := httpserver.ResourceMetadataURL("https://multica-mcp.example.com/mcp")
	if got != "https://multica-mcp.example.com/.well-known/oauth-protected-resource/mcp" {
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
	want := `resource_metadata="https://multica-mcp.example.com/.well-known/oauth-protected-resource/mcp"`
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

// B1: the body of a 401 or a 500 does not say which check failed.
// The reason goes only to the log.
func TestErrorBodyIsGeneric(t *testing.T) {
	e := newEnv(t)
	bad := e.signer.Token("u", func(c map[string]any) { c["aud"] = "otro-client" })
	resp := e.rpc(t, bad, "", initializeBody)
	body := readAll(t, resp.Body)
	if resp.StatusCode != 401 || strings.Contains(body, "audience") {
		t.Fatalf("401 body = %q (status %d)", body, resp.StatusCode)
	}
	if !strings.Contains(e.logs.String(), "audience") {
		t.Fatal("the log does not have the reason")
	}

	down := func(context.Context, string, *http.Request) (*auth.TokenInfo, error) {
		return nil, fmt.Errorf("oauth: %w: JWKS status 503", oauth.ErrKeySetUnavailable)
	}
	logs := &syncBuffer{}
	pub := httptest.NewServer(httpserver.NewPublic(httpserver.Config{
		ResourceURL: resourceURL, Issuer: oauthtest.Issuer, SessionTimeout: time.Minute,
	}, down, mcp.NewServer(&mcp.Implementation{Name: "t", Version: "1"}, nil),
		logging.New(logs, slog.LevelDebug), httpserver.NewMetrics(prometheus.NewRegistry())))
	defer pub.Close()
	req, _ := http.NewRequest(http.MethodPost, pub.URL+"/mcp", strings.NewReader(initializeBody))
	req.Header.Set("Authorization", "Bearer x")
	r2, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer r2.Body.Close()
	body = readAll(t, r2.Body)
	if r2.StatusCode != 500 || strings.Contains(body, "JWKS") || strings.Contains(body, "key set") {
		t.Fatalf("500 body = %q (status %d)", body, r2.StatusCode)
	}
	if !strings.Contains(logs.String(), "JWKS status 503") {
		t.Fatal("the log does not have the reason")
	}
}

func TestReadyz(t *testing.T) {
	var ready error
	srv := httptest.NewServer(httpserver.NewInternal(prometheus.NewRegistry(), func(context.Context) error { return ready }))
	defer srv.Close()
	get := func() (int, string) {
		r, err := http.Get(srv.URL + "/readyz")
		if err != nil {
			t.Fatal(err)
		}
		defer r.Body.Close()
		return r.StatusCode, readAll(t, r.Body)
	}
	if code, _ := get(); code != 200 {
		t.Fatalf("ready: %d", code)
	}
	ready = fmt.Errorf("store: dial tcp 10.0.0.1:5432: password=secret")
	code, body := get()
	if code != 503 || strings.Contains(body, "secret") || strings.Contains(body, "10.0.0.1") {
		t.Fatalf("not ready: %d %q", code, body)
	}
	// /healthz does not depend on the dependencies.
	r, _ := http.Get(srv.URL + "/healthz")
	r.Body.Close()
	if r.StatusCode != 200 {
		t.Fatalf("healthz: %d", r.StatusCode)
	}
}
