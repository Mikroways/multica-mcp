package httpserver_test

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	jose "github.com/go-jose/go-jose/v4"
	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/prometheus/client_golang/prometheus"

	"github.com/Mikroways/multica-mcp/internal/httpserver"
	"github.com/Mikroways/multica-mcp/internal/linking/linkingtest"
	"github.com/Mikroways/multica-mcp/internal/logging"
	"github.com/Mikroways/multica-mcp/internal/oauth"
	"github.com/Mikroways/multica-mcp/internal/oauth/oauthtest"
	"github.com/Mikroways/multica-mcp/internal/tools"
)

const resourceURL = "https://multica-mcp.example.com/mcp"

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
	// panicValue is the value that the test tool "explotar" panics with.
	panicValue atomic.Value
	signer     *oauthtest.Signer
	public     *httptest.Server
	intern     *httptest.Server
	logs       *syncBuffer
	linking    *linkingtest.Env
}

func newEnv(t *testing.T) *env { t.Helper(); return newEnvLog(t, false) }

// newEnvLog builds the environment. With raw = true, the logger has no
// redaction barrier and no time: a test of logs then sees every leak.
func newEnvLog(t *testing.T, raw bool) *env { t.Helper(); return newEnvWith(t, raw, tools.Options{}) }

// newEnvWith is newEnvLog with tool options. The tools log to the same logger.
func newEnvWith(t *testing.T, raw bool, opts tools.Options) *env {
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
	if raw {
		log = slog.New(slog.NewJSONHandler(logs, &slog.HandlerOptions{Level: slog.LevelDebug,
			ReplaceAttr: func(groups []string, a slog.Attr) slog.Attr {
				if len(groups) == 0 && a.Key == slog.TimeKey {
					return slog.Attr{}
				}
				return a
			}}))
	}
	e := &env{signer: s, logs: logs}
	e.panicValue.Store("boom")
	// A test-only tool that panics, to test the recovery inside the MCP SDK goroutines.
	e.linking = linkingtest.New(t, log)
	opts.Log = log
	server, err := tools.NewServer("test", e.linking.Service, opts)
	if err != nil {
		t.Fatal(err)
	}
	mcp.AddTool(server, &mcp.Tool{Name: "explotar"}, func(context.Context, *mcp.CallToolRequest, tools.NoInput) (*mcp.CallToolResult, any, error) {
		panic(e.panicValue.Load().(string))
	})
	reg := prometheus.NewRegistry()
	m := httpserver.NewMetrics(reg)
	pub := httpserver.NewPublic(httpserver.Config{
		ResourceURL:    resourceURL,
		Issuer:         oauthtest.Issuer,
		Scopes:         []string{"openid", "email", "multica-mcp"},
		SessionTimeout: time.Minute,
	}, v.Verify, server, log, m)
	e.public = httptest.NewServer(pub)
	e.intern = httptest.NewServer(httpserver.NewInternal(reg, func(context.Context) error { return nil }))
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
