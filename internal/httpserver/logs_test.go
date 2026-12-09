package httpserver_test

import (
	"context"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/Mikroways/multica-mcp/internal/oauth/oauthtest"
)

type bearer struct{ token string }

func (b bearer) RoundTrip(r *http.Request) (*http.Response, error) {
	r = r.Clone(r.Context())
	r.Header.Set("Authorization", "Bearer "+b.token)
	return http.DefaultTransport.RoundTrip(r)
}

// TestLogsNeverContainTokens covers acceptance criterion 3: no log line has the
// test token or a token-shaped value, also in the error paths.
func TestLogsNeverContainTokens(t *testing.T) {
	e := newEnv(t)
	valid := e.signer.Token("user-a", nil)
	other := e.signer.Token("user-b", nil)
	secrets := []string{valid, other}

	// Error paths: no token, each rejection, session of other user.
	e.rpc(t, "", "", initializeBody)
	for _, tc := range rejectedTokens(e.signer) {
		secrets = append(secrets, tc.token)
		e.rpc(t, tc.token, "", initializeBody)
	}
	resp := e.rpc(t, valid, "", initializeBody)
	e.rpc(t, other, resp.Header.Get("Mcp-Session-Id"), toolsListBody)
	// A path and a query with a token.
	if r, err := http.Get(e.public.URL + "/x/" + valid + "?access_token=" + valid); err == nil {
		r.Body.Close()
	}

	// Happy path: both tools, with elicitation.
	client := mcp.NewClient(&mcp.Implementation{Name: "t", Version: "1"}, &mcp.ClientOptions{
		ElicitationHandler: func(context.Context, *mcp.ElicitRequest) (*mcp.ElicitResult, error) {
			return &mcp.ElicitResult{Action: "accept", Content: map[string]any{"confirmar": true}}, nil
		},
	})
	cs, err := client.Connect(context.Background(), &mcp.StreamableClientTransport{
		Endpoint:   e.public.URL + "/mcp",
		HTTPClient: &http.Client{Transport: bearer{valid}, Timeout: 10 * time.Second},
	}, nil)
	if err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"estado_cuenta", "probar_confirmacion"} {
		if _, err := cs.CallTool(context.Background(), &mcp.CallToolParams{Name: name}); err != nil {
			t.Fatal(err)
		}
	}
	// A tool name with a token: the name must not reach the logs.
	_, _ = cs.CallTool(context.Background(), &mcp.CallToolParams{Name: valid})
	// A panic with the token inside a tool handler (SDK goroutine).
	e.panicValue.Store("leaked " + valid)
	res, err := cs.CallTool(context.Background(), &mcp.CallToolParams{Name: "explotar"})
	if err == nil && (res == nil || !res.IsError) {
		t.Fatalf("panicking tool did not return an error: %+v", res)
	}
	if err != nil && strings.Contains(err.Error(), valid) {
		t.Fatalf("error to the client contains the token")
	}
	// The server survived the panic.
	if _, err := cs.CallTool(context.Background(), &mcp.CallToolParams{Name: "estado_cuenta"}); err != nil {
		t.Fatalf("server did not survive the panic: %v", err)
	}
	cs.Close()

	logs := e.logs.String()
	for _, want := range []string{`"tool":"estado_cuenta"`, `"tool":"probar_confirmacion"`, `"status":401`, `"status":403`,
		`"msg":"tool panic recovered"`, `"tool":"explotar"`, `"result":"panic"`} {
		if !strings.Contains(logs, want) {
			t.Fatalf("logs do not contain %s (the test needs real log lines):\n%s", want, logs)
		}
	}
	for _, s := range secrets {
		if strings.Contains(logs, s) {
			t.Fatalf("logs contain a test token")
		}
	}
	for _, bad := range []string{"eyJ", "Bearer", oauthtest.Email, "access_token"} {
		if strings.Contains(logs, bad) {
			t.Fatalf("logs contain %q:\n%s", bad, logs)
		}
	}
}
