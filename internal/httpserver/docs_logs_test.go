package httpserver_test

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/Mikroways/multica-mcp/internal/multica/multicatest"
	"github.com/Mikroways/multica-mcp/internal/oauth/oauthtest"
)

const (
	secretDocID = "0190a1b2-0000-7000-8000-0000000000d1"
	otherDocID  = "0190a1b2-0000-7000-8000-0000000000d2"
)

// docLogs is a linked user with 22 docs, one of them private and long.
type docLogs struct {
	e       *env
	cs      *mcp.ClientSession
	secrets []string // values that the logs must not have
}

func newDocLogs(t *testing.T) *docLogs {
	t.Helper()
	e := newEnvLog(t, true)
	fake := e.linking.Fake
	user := fake.AddUser(oauthtest.Email, multicatest.Workspace{ID: "ws-1", Name: "Acme", Slug: "acme", IssuePrefix: "MW"})
	fake.SetDoc("ws-1", multicatest.Doc{ID: secretDocID, Title: "SECRET-TITLE", OwnerID: user,
		Content: "SECRET-CONTENT texto-buscado " + strings.Repeat("a", 25000)})
	for i := range 21 {
		fake.SetDoc("ws-1", multicatest.Doc{ID: "doc-" + string(rune('a'+i)), Title: "SECRET-TITLE", Content: "SECRET-SNIPPET texto-buscado"})
	}
	token := e.signer.Token("user-a", nil)
	cs, err := mcp.NewClient(&mcp.Implementation{Name: "t", Version: "1"}, nil).Connect(context.Background(),
		&mcp.StreamableClientTransport{Endpoint: e.public.URL + "/mcp",
			HTTPClient: &http.Client{Transport: bearer{token}, Timeout: 10 * time.Second}}, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { cs.Close() })
	l := &docLogs{e: e, cs: cs}
	l.call(t, "vincular_cuenta", nil)
	l.call(t, "confirmar_codigo", map[string]any{"codigo": fake.Code(oauthtest.Email)})
	l.secrets = []string{"SECRET", "texto-buscado", "q=", secretDocID, otherDocID, "doc-a", "no-es-un-id", "no-es-un-cursor", "Acme",
		token, fake.PATs()[0], oauthtest.Email, multicatest.DocOwner}
	return l
}

func (l *docLogs) call(t *testing.T, tool string, args map[string]any) (bool, map[string]any) {
	t.Helper()
	res, err := l.cs.CallTool(context.Background(), &mcp.CallToolParams{Name: tool, Arguments: args})
	if err != nil {
		t.Fatalf("%s: %v", tool, err)
	}
	b, _ := json.Marshal(res.StructuredContent)
	var st map[string]any
	_ = json.Unmarshal(b, &st)
	return res.IsError, st
}

// fail makes Multica fail in many ways, with the secrets in the body.
func (l *docLogs) fail(t *testing.T, tool, pattern string, args map[string]any) {
	t.Helper()
	body := `{"error":"` + strings.Join(l.secrets, " ") + `","code":"SECRET"}`
	for _, f := range []struct {
		status int
		body   string
	}{{400, body}, {403, body}, {500, body}, {200, body[:len(body)-1]}} {
		if f.status == 500 {
			l.e.linking.Fake.FailRead(pattern, f.status, f.body)
		} else {
			l.e.linking.Fake.FailNext(pattern, f.status, f.body)
		}
		if isErr, _ := l.call(t, tool, args); !isErr {
			t.Errorf("%s with a %d: no error", tool, f.status)
		}
	}
}

// check checks that the logs have the wanted values and no secret. A cursor
// and its hash are secrets too.
func (l *docLogs) check(t *testing.T, cursor any, wants ...string) {
	t.Helper()
	cur, _ := cursor.(string)
	b, err := base64.RawURLEncoding.DecodeString(cur)
	var values struct {
		Hash string `json:"f"`
	}
	if err != nil || json.Unmarshal(b, &values) != nil || values.Hash == "" {
		t.Fatalf("no cursor, the test checks nothing: %v", cursor)
	}
	logs := l.e.logs.String()
	for _, want := range wants {
		if !strings.Contains(logs, want) {
			t.Fatalf("logs do not contain %s (the test needs real log lines):\n%s", want, logs)
		}
	}
	for _, s := range append(l.secrets, cur, values.Hash) {
		if strings.Contains(logs, s) {
			t.Errorf("logs contain a test value %q", s)
		}
	}
}

// LABSMW-256: the logs of buscar_docs have no text, title, snippet, ID or
// cursor, also in the errors.
func TestSearchDocsLogsNeverContainTheText(t *testing.T) {
	l := newDocLogs(t)
	args := map[string]any{"texto": "texto-buscado", "incluir_privados": true}
	isErr, st := l.call(t, "buscar_docs", args)
	if isErr || len(st["docs"].([]any)) != 20 {
		t.Fatalf("search: %v", st)
	}
	page2 := map[string]any{"texto": "texto-buscado", "incluir_privados": true, "cursor": st["cursor"]}
	l.call(t, "buscar_docs", page2)
	l.call(t, "buscar_docs", map[string]any{"texto": "texto-buscado", "cursor": st["cursor"]}) // of other filters
	l.call(t, "buscar_docs", map[string]any{"texto": "texto-buscado", "cursor": "no-es-un-cursor"})
	l.call(t, "buscar_docs", map[string]any{"texto": strings.Repeat("texto-buscado", 20)})
	l.fail(t, "buscar_docs", "GET /api/docs/search", args)
	l.fail(t, "buscar_docs", "GET /api/docs/search", page2)
	l.check(t, st["cursor"], `"tool":"buscar_docs"`, `"multica_route":"/api/docs/search"`, `"multica_status":400`, `"multica_status":500`)
}

// The logs of ver_doc have no ID, title, content or cursor, also in the errors.
func TestViewDocLogsNeverContainTheDoc(t *testing.T) {
	l := newDocLogs(t)
	args := map[string]any{"id": secretDocID}
	isErr, st := l.call(t, "ver_doc", args)
	if isErr || !strings.Contains(st["contenido"].(string), "SECRET-CONTENT") {
		t.Fatalf("doc: %v", st)
	}
	part2 := map[string]any{"id": secretDocID, "cursor": st["cursor"]}
	l.call(t, "ver_doc", part2)
	l.call(t, "ver_doc", map[string]any{"id": otherDocID}) // 404
	l.call(t, "ver_doc", map[string]any{"id": otherDocID, "cursor": st["cursor"]})
	l.call(t, "ver_doc", map[string]any{"id": secretDocID, "cursor": "no-es-un-cursor"})
	l.call(t, "ver_doc", map[string]any{"id": "no-es-un-id"})
	l.e.linking.Fake.FailNext("GET /api/docs/{id}", 200, `"`+strings.Repeat("SECRET-CONTENT", 1<<17)+`"`) // too large
	l.call(t, "ver_doc", args)
	l.fail(t, "ver_doc", "GET /api/docs/{id}", args)
	l.fail(t, "ver_doc", "GET /api/docs/{id}", part2)
	l.check(t, st["cursor"], `"tool":"ver_doc"`, `"multica_route":"/api/docs/{id}"`, `"multica_status":403`, `"multica_status":500`)
}
