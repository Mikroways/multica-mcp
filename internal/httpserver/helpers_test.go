package httpserver_test

import (
	"bytes"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	jose "github.com/go-jose/go-jose/v4"
	"github.com/prometheus/client_golang/prometheus"

	"github.com/Mikroways/multica-mcp/internal/httpserver"
	"github.com/Mikroways/multica-mcp/internal/logging"
	"github.com/Mikroways/multica-mcp/internal/oauth"
	"github.com/Mikroways/multica-mcp/internal/oauth/oauthtest"
	"github.com/Mikroways/multica-mcp/internal/tools"
)

const resourceURL = "https://mcp.example/mcp"

// syncBuffer is a bytes.Buffer safe for concurrent writes.
type syncBuffer struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (b *syncBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.Write(p)
}

func (b *syncBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.String()
}

type env struct {
	signer *oauthtest.Signer
	public *httptest.Server
	intern *httptest.Server
	logs   *syncBuffer
}

func newEnv(t *testing.T) *env {
	t.Helper()
	s := oauthtest.NewSigner()
	v, err := oauth.NewVerifier(oauth.Config{
		Issuer: oauthtest.Issuer, Audience: oauthtest.Audience,
		AllowedAZP: []string{oauthtest.ClientID}, AllowedAlgs: []string{"RS256"},
		ClockSkew: 30 * time.Second,
	}, s.KeySet())
	if err != nil {
		t.Fatal(err)
	}
	logs := &syncBuffer{}
	log := logging.New(logs, slog.LevelDebug)
	reg := prometheus.NewRegistry()
	m := httpserver.NewMetrics(reg)
	pub := httpserver.NewPublic(httpserver.Config{
		ResourceURL:    resourceURL,
		Issuer:         oauthtest.Issuer,
		Scopes:         []string{"openid", "email", "multica-mcp"},
		SessionTimeout: time.Minute,
	}, v.Verify, tools.NewServer("test"), log, m)
	e := &env{signer: s, logs: logs,
		public: httptest.NewServer(pub), intern: httptest.NewServer(httpserver.NewInternal(reg))}
	t.Cleanup(e.public.Close)
	t.Cleanup(e.intern.Close)
	return e
}

// rpc sends one JSON-RPC message to /mcp.
func (e *env) rpc(t *testing.T, token, session, body string) *http.Response {
	t.Helper()
	req, _ := http.NewRequest(http.MethodPost, e.public.URL+"/mcp", strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json, text/event-stream")
	req.Header.Set("Mcp-Protocol-Version", "2025-11-25")
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	if session != "" {
		req.Header.Set("Mcp-Session-Id", session)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { resp.Body.Close() })
	return resp
}

const initializeBody = `{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-11-25","capabilities":{},"clientInfo":{"name":"t","version":"1"}}}`

const toolsListBody = `{"jsonrpc":"2.0","id":2,"method":"tools/list","params":{}}`

func readAll(t *testing.T, r io.Reader) string {
	t.Helper()
	b, err := io.ReadAll(r)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func decode(t *testing.T, r io.Reader, v any) {
	t.Helper()
	if err := json.NewDecoder(r).Decode(v); err != nil {
		t.Fatal(err)
	}
}

// rejectedTokens are the tokens of acceptance criterion 1, with the expected status.
func rejectedTokens(s *oauthtest.Signer) []struct {
	name   string
	token  string
	status int
} {
	return []struct {
		name   string
		token  string
		status int
	}{
		{"id token", s.Token("u", func(c map[string]any) { c["typ"] = "ID" }), 401},
		{"other audience", s.Token("u", func(c map[string]any) { c["aud"] = "otro-client" }), 401},
		{"azp not allowed", s.Token("u", func(c map[string]any) { c["azp"] = "otro-client" }), 401},
		{"alg not allowed", s.Sign(jose.HS256, oauthtest.Claims("u")), 401},
		{"expired", s.Token("u", func(c map[string]any) { c["exp"] = time.Now().Add(-time.Hour).Unix() }), 401},
		{"malformed", "eyJhbGciOiJSUzI1NiJ9.eyJzdWIiOiJ4In0.bad", 401},
		{"without email_verified", s.Token("u", func(c map[string]any) { delete(c, "email_verified") }), 403},
	}
}
