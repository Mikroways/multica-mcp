package httpserver_test

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"net/http"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/Mikroways/multica-mcp/internal/keyring"
	"github.com/Mikroways/multica-mcp/internal/multica/multicatest"
	"github.com/Mikroways/multica-mcp/internal/oauth/oauthtest"
	"github.com/Mikroways/multica-mcp/internal/tools"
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

// TestLinkingLogsNeverContainSecrets covers acceptance criterion 3 of stage 2.
// The logger has no redaction barrier: the test sees every leak. It searches
// for the exact test values: the Keycloak token, the Multica JWT, the PAT,
// the PAT ID, the code and the email. It covers the error paths too.
func TestLinkingLogsNeverContainSecrets(t *testing.T) {
	e := newEnvLog(t, true)
	fake := e.linking.Fake
	fake.AddUser(oauthtest.Email, multicatest.Workspace{ID: "ws-1", Name: "Acme", Slug: "acme"})
	token := e.signer.Token("user-a", nil)
	cs, err := mcp.NewClient(&mcp.Implementation{Name: "t", Version: "1"}, nil).Connect(context.Background(),
		&mcp.StreamableClientTransport{Endpoint: e.public.URL + "/mcp",
			HTTPClient: &http.Client{Transport: bearer{token}, Timeout: 10 * time.Second}}, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer cs.Close()
	callT := func(name string, args map[string]any) string {
		t.Helper()
		res, err := cs.CallTool(context.Background(), &mcp.CallToolParams{Name: name, Arguments: args})
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		return res.Content[0].(*mcp.TextContent).Text
	}

	callT("vincular_cuenta", map[string]any{})
	code := fake.Code(oauthtest.Email)
	wrong := "000000"
	if code == wrong {
		wrong = "111111"
	}
	callT("confirmar_codigo", map[string]any{"codigo": wrong}) // error path: wrong code
	if got := callT("confirmar_codigo", map[string]any{"codigo": code}); !strings.Contains(got, "Cuenta vinculada") {
		t.Fatalf("link: %q", got)
	}
	pat := fake.PATs()[0]
	jwts := fake.JWTs()
	callT("listar_workspaces", map[string]any{})
	// Error path: a 500 of Multica with the secrets in the body.
	fake.FailRead("GET /api/workspaces", 500, `{"error":"`+pat+` `+strings.Join(jwts, " ")+` `+code+`"}`)
	callT("listar_workspaces", map[string]any{})
	// Error path: Multica down while unlinking.
	fake.FailNext("DELETE /api/tokens/{id}", 503, `{"error":"`+pat+`"}`)
	callT("desvincular_cuenta", map[string]any{})
	// Error path: the user revokes the PAT in Multica (401 → invalid), then the cleanup job runs.
	fake.Revoke(pat)
	if got := callT("listar_workspaces", map[string]any{}); !strings.Contains(got, "venció") {
		t.Fatalf("after revoke: %q", got)
	}
	if n, err := e.linking.Service.Cleanup(context.Background()); err != nil || n != 1 {
		t.Fatalf("cleanup: %d %v", n, err)
	}

	logs := e.logs.String()
	for _, want := range []string{`"tool":"vincular_cuenta"`, `"tool":"confirmar_codigo"`, `"tool":"listar_workspaces"`,
		`"tool":"desvincular_cuenta"`, `"msg":"account linked"`, `"msg":"link invalidated"`, `"msg":"link removed"`,
		`"reason":"multica_401"`} {
		if !strings.Contains(logs, want) {
			t.Fatalf("logs do not contain %s (the test needs real log lines):\n%s", want, logs)
		}
	}
	secrets := append([]string{token, pat, fake.TokenID(pat), oauthtest.Email}, jwts...)
	for _, s := range secrets {
		if s == "" {
			t.Fatal("empty test value")
		}
		if strings.Contains(logs, s) {
			t.Fatalf("logs contain a test secret")
		}
	}
	for _, c := range []string{code, wrong} {
		if regexp.MustCompile(`\b` + c + `\b`).MatchString(logs) {
			t.Fatalf("logs contain a code")
		}
	}
	for _, bad := range []string{"eyJ", "mul_", "Bearer"} {
		if strings.Contains(logs, bad) {
			t.Fatalf("logs contain %q", bad)
		}
	}
}

// TestIssueToolsLogsNeverContainSecrets covers the logs of stage 3: no
// `confirmacion`, PAT, token, email or text of a tool argument, also when
// Multica fails with the secrets in the body.
func TestIssueToolsLogsNeverContainSecrets(t *testing.T) {
	mac, err := keyring.NewMAC(base64.StdEncoding.EncodeToString(bytes.Repeat([]byte{5}, 32)))
	if err != nil {
		t.Fatal(err)
	}
	e := newEnvWith(t, true, tools.Options{Fallback: tools.FallbackSigned, ConfirmationMAC: mac})
	fake := e.linking.Fake
	fake.AddUser(oauthtest.Email, multicatest.Workspace{ID: "ws-1", Name: "Acme", Slug: "acme", IssuePrefix: "MW"})
	fake.AddAgent("ws-1", "agent-1", "Ingeniero")
	fake.AddIssue("ws-1", multicatest.Issue{Title: "Título secreto", AssigneeType: "agent", AssigneeID: "agent-1"})
	token := e.signer.Token("user-a", nil)
	cs, err := mcp.NewClient(&mcp.Implementation{Name: "t", Version: "1"}, nil).Connect(context.Background(),
		&mcp.StreamableClientTransport{Endpoint: e.public.URL + "/mcp",
			HTTPClient: &http.Client{Transport: bearer{token}, Timeout: 10 * time.Second}}, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer cs.Close()
	callT := func(name string, args map[string]any) map[string]any {
		t.Helper()
		res, err := cs.CallTool(context.Background(), &mcp.CallToolParams{Name: name, Arguments: args})
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		var st map[string]any
		b, _ := json.Marshal(res.StructuredContent)
		_ = json.Unmarshal(b, &st)
		return st
	}
	callT("vincular_cuenta", map[string]any{})
	callT("confirmar_codigo", map[string]any{"codigo": fake.Code(oauthtest.Email)})
	pat := fake.PATs()[0]

	const comment = "texto-del-comentario-de-prueba"
	st := callT("comentar_issue", map[string]any{"issue": "MW-1", "texto": comment})
	confirmation, _ := st["valor_confirmacion"].(string)
	if confirmation == "" {
		t.Fatalf("no confirmacion: %v", st)
	}
	if st := callT("comentar_issue", map[string]any{"issue": "MW-1", "texto": comment, "confirmacion": confirmation}); st["hecho"] != true {
		t.Fatalf("comment: %v", st)
	}
	// Error paths: a used value, and 500s of Multica with the secrets in the body.
	callT("comentar_issue", map[string]any{"issue": "MW-1", "texto": comment, "confirmacion": confirmation})
	fake.FailRead("GET /api/issues", 500, `{"error":"`+pat+` `+confirmation+`"}`)
	callT("listar_issues", map[string]any{"asignado": "Ingeniero"})
	fake.FailNext("POST /api/issues", 500, `{"error":"`+pat+`","code":"`+pat+`"}`)
	callT("crear_issue", map[string]any{"titulo": "titulo-de-prueba"})
	callT("ver_issue", map[string]any{"issue": "MW-1"})
	fake.FailRead("GET /api/issues/{id}/comments", 500, `{"error":"`+pat+` `+comment+`"}`)
	callT("ver_issue", map[string]any{"issue": "MW-1", "comentarios_desde": "2026-11-02T00:00:00Z"})
	callT("ver_estado", map[string]any{})
	// The issue table: a date, a cursor and 500s with the secrets in the body.
	const since = "2026-11-01T00:00:00Z"
	callT("listar_issues", map[string]any{"desde": since})
	fake.FailRead("POST /api/issues/table/rows", 500, `{"error":"`+pat+` `+confirmation+`"}`)
	callT("listar_issues", map[string]any{"desde": since, "asignado": "Ingeniero"})
	callT("contar_issues", map[string]any{"agrupar_por": "asignado", "desde": since})
	fake.FailRead("POST /api/issues/table/facets", 500, `{"error":"`+pat+`"}`)
	callT("contar_issues", map[string]any{})

	logs := e.logs.String()
	for _, want := range []string{`"tool":"comentar_issue"`, `"tool":"listar_issues"`, `"tool":"crear_issue"`,
		`"tool":"contar_issues"`, `"multica_route":"/api/issues/table/rows"`, `"multica_route":"/api/issues/table/facets"`,
		`"tool":"ver_issue"`, `"multica_route":"/api/issues/{id}/comments"`,
		`"msg":"tool error"`, `"multica_status":500`, `"multica_route":"/api/issues"`} {
		if !strings.Contains(logs, want) {
			t.Fatalf("logs do not contain %s (the test needs real log lines):\n%s", want, logs)
		}
	}
	for _, s := range []string{token, pat, confirmation, oauthtest.Email, comment, "titulo-de-prueba", "Título secreto", "Ingeniero", since, "2026-11-02"} {
		if strings.Contains(logs, s) {
			t.Fatalf("logs contain a test value %q", s)
		}
	}
	for _, bad := range []string{"eyJ", "mul_", "Bearer"} {
		if strings.Contains(logs, bad) {
			t.Fatalf("logs contain %q", bad)
		}
	}
}

// TestSearchLogsNeverContainTheText covers buscar_issues: the search text is
// not in the logs, also when Multica fails with the text in the body.
func TestSearchLogsNeverContainTheText(t *testing.T) {
	e := newEnvLog(t, true)
	fake := e.linking.Fake
	fake.AddUser(oauthtest.Email, multicatest.Workspace{ID: "ws-1", Name: "Acme", Slug: "acme", IssuePrefix: "MW"})
	fake.AddProject("ws-1", "proj-1", "Multica MCP")
	fake.AddIssue("ws-1", multicatest.Issue{Title: "Acceso texto-buscado-de-prueba", ProjectID: "proj-1"})
	token := e.signer.Token("user-a", nil)
	cs, err := mcp.NewClient(&mcp.Implementation{Name: "t", Version: "1"}, nil).Connect(context.Background(),
		&mcp.StreamableClientTransport{Endpoint: e.public.URL + "/mcp",
			HTTPClient: &http.Client{Transport: bearer{token}, Timeout: 10 * time.Second}}, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer cs.Close()
	callT := func(args map[string]any) string {
		t.Helper()
		res, err := cs.CallTool(context.Background(), &mcp.CallToolParams{Name: "buscar_issues", Arguments: args})
		if err != nil {
			t.Fatalf("buscar_issues: %v", err)
		}
		return res.Content[0].(*mcp.TextContent).Text
	}
	if res, err := cs.CallTool(context.Background(), &mcp.CallToolParams{Name: "vincular_cuenta"}); err != nil || res.IsError {
		t.Fatalf("vincular_cuenta: %v", err)
	}
	if res, err := cs.CallTool(context.Background(), &mcp.CallToolParams{Name: "confirmar_codigo",
		Arguments: map[string]any{"codigo": fake.Code(oauthtest.Email)}}); err != nil || res.IsError {
		t.Fatalf("confirmar_codigo: %v", err)
	}

	const text = "texto-buscado-de-prueba"
	if got := callT(map[string]any{"texto": text, "proyecto": "multica"}); !strings.Contains(got, "Encontré 1 issue abierto.") {
		t.Fatalf("search: %q", got)
	}
	callT(map[string]any{"texto": text, "pagina": 2})
	callT(map[string]any{"texto": "otro-texto-sin-resultados"})
	// Error paths: Multica fails with the text in the body.
	fake.FailRead("GET /api/issues/search", 500, `{"error":"`+text+`","code":"`+text+`"}`)
	callT(map[string]any{"texto": text})
	fake.FailRead("GET /api/issues/search", 500, `{"error":"`+text+`"}`)
	callT(map[string]any{"texto": text, "desde": "2026-11-02T00:00:00Z"})
	fake.FailNext("GET /api/issues/search", 400, `{"error":"bad `+text+`"}`)
	callT(map[string]any{"texto": text, "incluir_cerrados": true})
	fake.FailRead("GET /api/projects", 503, `{"error":"`+text+`"}`)
	callT(map[string]any{"texto": text, "proyecto": "multica"})

	logs := e.logs.String()
	for _, want := range []string{`"tool":"buscar_issues"`, `"msg":"tool error"`, `"multica_status":500`,
		`"multica_status":400`, `"multica_route":"/api/issues/search"`, `"multica_route":"/api/projects"`} {
		if !strings.Contains(logs, want) {
			t.Fatalf("logs do not contain %s (the test needs real log lines):\n%s", want, logs)
		}
	}
	for _, s := range []string{text, "otro-texto-sin-resultados", "texto-buscado", "q=", "Multica MCP", "2026-11-02"} {
		if strings.Contains(logs, s) {
			t.Fatalf("logs contain a test value %q", s)
		}
	}
}

// TestAgentToolsLogsNeverContainSecrets covers listar_agentes and
// historial_ejecuciones (LABSMW-215): the instructions, the MCP
// configuration, the environment, the credentials of a run and the emails
// that Multica sends are not in the logs, also when Multica fails with
// them in the body.
func TestAgentToolsLogsNeverContainSecrets(t *testing.T) {
	e := newEnvLog(t, true)
	fake := e.linking.Fake
	user := fake.AddUser(oauthtest.Email, multicatest.Workspace{ID: "ws-1", Name: "Acme", Slug: "acme", IssuePrefix: "MW"})
	fake.AddMember("ws-1", user, "Ana Pérez")
	fake.AddAgent("ws-1", "agent-1", "Ingeniero")
	fake.AddAgent("ws-1", "agent-2", "Privado")
	fake.AddRuntime("ws-1", "rt-1", "Laptop")
	secrets := []string{"SECRET-INSTRUCTIONS", "SECRET-SYSTEM", "SECRET-MCP", "SECRET-ARG", "SECRET-ENV",
		"SECRET-DAEMON", "SECRET-CONTEXT", "SECRET-AUTH", "SECRET-COMMENT", "owner@example.com", "ini@example.com"}
	fake.SetAgentJSON("ws-1", "agent-1", map[string]any{"instructions": "SECRET-INSTRUCTIONS",
		"system_instructions": "SECRET-SYSTEM", "mcp_config": map[string]any{"env": map[string]any{"K": "SECRET-MCP"}},
		"custom_args": []string{"SECRET-ARG"}, "custom_env": map[string]any{"SECRET-ENV": "x"},
		"runtime_id": "rt-1", "owner_id": user, "owner_email": "owner@example.com"})
	fake.AddRun("ws-1", map[string]any{"id": "t-1", "agent_id": "agent-1", "status": "failed",
		"created_at":              time.Now().UTC().Add(-time.Hour).Format(time.RFC3339),
		"remote_mcp_daemon_token": "SECRET-DAEMON", "workspace_context": "SECRET-CONTEXT", "auth_token": "SECRET-AUTH",
		"trigger_comment_content": "SECRET-COMMENT", "initiator_email": "ini@example.com",
		"attribution": map[string]any{"source": "direct_human", "precise": true,
			"originator": map[string]any{"id": user, "name": "Ana", "email": "ini@example.com"}}})
	fake.DenyRuns("ws-1", "agent-2")
	token := e.signer.Token("user-a", nil)
	cs, err := mcp.NewClient(&mcp.Implementation{Name: "t", Version: "1"}, nil).Connect(context.Background(),
		&mcp.StreamableClientTransport{Endpoint: e.public.URL + "/mcp",
			HTTPClient: &http.Client{Transport: bearer{token}, Timeout: 10 * time.Second}}, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer cs.Close()
	callT := func(name string, args map[string]any) {
		t.Helper()
		if _, err := cs.CallTool(context.Background(), &mcp.CallToolParams{Name: name, Arguments: args}); err != nil {
			t.Fatalf("%s: %v", name, err)
		}
	}
	callT("vincular_cuenta", map[string]any{})
	callT("confirmar_codigo", map[string]any{"codigo": fake.Code(oauthtest.Email)})
	pat := fake.PATs()[0]

	callT("listar_agentes", map[string]any{})
	callT("historial_ejecuciones", map[string]any{})
	callT("historial_ejecuciones", map[string]any{"agente": "Privado"})
	body := `{"error":"` + strings.Join(secrets, " ") + " " + pat + `"}`
	fake.FailRead("GET /api/agents/{id}/tasks", 500, body)
	callT("historial_ejecuciones", map[string]any{"agente": "Ingeniero"})
	// Without the runtimes, listar_agentes still answers.
	fake.FailRead("GET /api/runtimes", 500, body)
	callT("listar_agentes", map[string]any{})
	fake.FailRead("GET /api/agents", 500, body)
	callT("listar_agentes", map[string]any{})

	logs := e.logs.String()
	for _, want := range []string{`"tool":"historial_ejecuciones"`, `"tool":"listar_agentes"`, `"msg":"tool error"`,
		`"multica_route":"/api/agents"`, `"multica_route":"/api/runtimes"`,
		`"multica_route":"/api/agents/{id}/tasks"`, `"multica_status":500`} {
		if !strings.Contains(logs, want) {
			t.Fatalf("logs do not contain %s (the test needs real log lines):\n%s", want, logs)
		}
	}
	for _, s := range append(secrets, token, pat, oauthtest.Email, "agent-1", "agent-2", "Ingeniero", "Privado") {
		if strings.Contains(logs, s) {
			t.Fatalf("logs contain a test value %q", s)
		}
	}
}

// listar_miembros and listar_proyectos: no email, no avatar and no name in
// the logs, also when Multica fails with those values in the body.
func TestDirectoryLogsNeverContainPeople(t *testing.T) {
	e := newEnvLog(t, true)
	fake := e.linking.Fake
	user := fake.AddUser(oauthtest.Email, multicatest.Workspace{ID: "ws-1", Name: "Acme", Slug: "acme", IssuePrefix: "MW"})
	fake.AddMember("ws-1", user, "Ana Pérez")
	fake.AddMember("ws-1", "user-mail", "eva.gomez@correo.example")
	fake.AddProject("ws-1", "proj-1", "Proyecto Secreto")
	fake.AddIssue("ws-1", multicatest.Issue{Title: "Login", ProjectID: "proj-1"})
	token := e.signer.Token("user-a", nil)
	cs, err := mcp.NewClient(&mcp.Implementation{Name: "t", Version: "1"}, nil).Connect(context.Background(),
		&mcp.StreamableClientTransport{Endpoint: e.public.URL + "/mcp",
			HTTPClient: &http.Client{Transport: bearer{token}, Timeout: 10 * time.Second}}, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer cs.Close()
	callT := func(name string, args map[string]any) {
		t.Helper()
		if _, err := cs.CallTool(context.Background(), &mcp.CallToolParams{Name: name, Arguments: args}); err != nil {
			t.Fatalf("%s: %v", name, err)
		}
	}
	callT("vincular_cuenta", map[string]any{})
	callT("confirmar_codigo", map[string]any{"codigo": fake.Code(oauthtest.Email)})
	pat := fake.PATs()[0]
	people := []string{"Ana Pérez", "eva.gomez", "correo.example", "avatars.example.com",
		multicatest.MemberEmail(user), multicatest.MemberEmail("user-mail"), "Proyecto Secreto", "proj-1", "user-mail"}
	body := `{"error":"` + strings.Join(people, " ") + " " + pat + `"}`

	callT("listar_miembros", map[string]any{})
	callT("listar_proyectos", map[string]any{})
	fake.FailRead("GET /api/workspaces/{wsid}/members", 500, body)
	callT("listar_miembros", map[string]any{})
	fake.FailRead("GET /api/projects", 500, body)
	callT("listar_proyectos", map[string]any{})
	fake.FailRead("POST /api/issues/table/groups", 500, body)
	callT("listar_proyectos", map[string]any{})
	// A 403, and a 200 that is not valid JSON.
	for pattern, tool := range map[string]string{"GET /api/workspaces/{wsid}/members": "listar_miembros",
		"GET /api/projects": "listar_proyectos", "POST /api/issues/table/groups": "listar_proyectos"} {
		fake.FailNext(pattern, 403, body)
		callT(tool, map[string]any{})
		fake.FailNext(pattern, 200, body[:len(body)-1])
		callT(tool, map[string]any{})
	}

	logs := e.logs.String()
	for _, want := range []string{`"tool":"listar_miembros"`, `"tool":"listar_proyectos"`, `"multica_route":"/api/workspaces/{id}/members"`,
		`"multica_route":"/api/projects"`, `"multica_route":"/api/issues/table/groups"`, `"multica_status":500`,
		`"multica_status":403`, `"reason":"other"`} {
		if !strings.Contains(logs, want) {
			t.Fatalf("logs do not contain %s (the test needs real log lines):\n%s", want, logs)
		}
	}
	for _, s := range append(people, token, pat, oauthtest.Email) {
		if strings.Contains(logs, s) {
			t.Fatalf("logs contain a test value %q", s)
		}
	}
}

// uso_personas (LABSMW-239): no person, email, title or comment in the logs,
// also when Multica fails with those values in the body.
func TestPeopleUseLogsNeverContainPeople(t *testing.T) {
	e := newEnvLog(t, true)
	fake := e.linking.Fake
	user := fake.AddUser(oauthtest.Email, multicatest.Workspace{ID: "ws-1", Name: "Acme", Slug: "acme", IssuePrefix: "MW"})
	fake.AddMember("ws-1", user, "Ana Pérez")
	fake.AddAgent("ws-1", "agent-1", "Ingeniero")
	now := time.Now().UTC()
	is := fake.AddIssue("ws-1", multicatest.Issue{Title: "SECRET-TITLE", Description: "SECRET-DESCRIPTION",
		CreatorType: "member", CreatorID: user, CreatedAt: now.Add(-time.Hour)})
	fake.AddComment("ws-1", multicatest.Comment{IssueID: is.ID, AuthorType: "member", AuthorID: user, Content: "SECRET-COMMENT", CreatedAt: now.Add(-time.Minute)})
	fake.AddRun("ws-1", map[string]any{"id": "t-1", "agent_id": "agent-1", "status": "completed",
		"created_at": now.Add(-time.Hour).Format(time.RFC3339), "attribution": map[string]any{"source": "direct_human",
			"originator": map[string]any{"id": "user-out", "name": "Raúl", "email": "raul@example.com"}}})
	// A chain, on an archived agent with its configuration.
	fake.AddAgent("ws-1", "agent-old", "Viejo")
	fake.SetAgentJSON("ws-1", "agent-old", map[string]any{"archived_at": "2026-12-10T00:00:00Z",
		"mcp_config": map[string]any{"token": "SECRET-MCP"}, "custom_args": []string{"SECRET-ARGS"}})
	fake.AddRun("ws-1", map[string]any{"id": "run-child", "agent_id": "agent-old", "status": "completed",
		"created_at": now.Add(-time.Hour).Format(time.RFC3339), "attribution": map[string]any{"source": "delegation",
			"delegated_from_task_id": "run-parent", "originator": map[string]any{"id": "user-out", "name": "Raúl"}}})
	token := e.signer.Token("user-a", nil)
	cs, err := mcp.NewClient(&mcp.Implementation{Name: "t", Version: "1"}, nil).Connect(context.Background(),
		&mcp.StreamableClientTransport{Endpoint: e.public.URL + "/mcp",
			HTTPClient: &http.Client{Transport: bearer{token}, Timeout: 10 * time.Second}}, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer cs.Close()
	callT := func(name string, args map[string]any) *mcp.CallToolResult {
		t.Helper()
		res, err := cs.CallTool(context.Background(), &mcp.CallToolParams{Name: name, Arguments: args})
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		return res
	}
	callT("vincular_cuenta", map[string]any{})
	callT("confirmar_codigo", map[string]any{"codigo": fake.Code(oauthtest.Email)})
	pat := fake.PATs()[0]
	secrets := []string{"Ana Pérez", "Raúl", "raul@example.com", "user-out", multicatest.MemberEmail(user),
		"SECRET-TITLE", "SECRET-DESCRIPTION", "SECRET-COMMENT", is.ID, "2026-12-01",
		"run-child", "run-parent", "agent-old", "Viejo", "SECRET-MCP", "SECRET-ARGS"}
	body := `{"error":"` + strings.Join(secrets, " ") + " " + pat + `"}`

	if res := callT("uso_personas", map[string]any{}); res.IsError || !strings.Contains(res.Content[0].(*mcp.TextContent).Text, "Raúl: 2 ejecuciones") {
		t.Fatalf("error: %+v", res.Content[0])
	}
	callT("uso_personas", map[string]any{"desde": "2026-12-01"}) // not a valid date
	wants := []string{`"tool":"uso_personas"`, `"multica_status":403`, `"reason":"other"`}
	for pattern, route := range map[string]string{
		"POST /api/issues/table/facets":      "/api/issues/table/facets",
		"POST /api/issues/table/rows":        "/api/issues/table/rows",
		"GET /api/issues/{id}/comments":      "/api/issues/{id}/comments",
		"GET /api/agents":                    "/api/agents",
		"GET /api/agents/{id}/tasks":         "/api/agents/{id}/tasks",
		"GET /api/workspaces/{wsid}/members": "/api/workspaces/{id}/members",
	} {
		// 403, except where it means "nothing to see" for one issue or agent.
		if !strings.Contains(pattern, "{id}") {
			fake.FailNext(pattern, 403, body)
			callT("uso_personas", map[string]any{})
		}
		fake.FailNext(pattern, 400, body)
		callT("uso_personas", map[string]any{})
		fake.FailNext(pattern, 200, body[:len(body)-1]) // not valid JSON
		callT("uso_personas", map[string]any{})
		wants = append(wants, `"multica_route":"`+route+`"`)
	}

	logs := e.logs.String()
	for _, want := range wants {
		if !strings.Contains(logs, want) {
			t.Fatalf("logs do not contain %s (the test needs real log lines):\n%s", want, logs)
		}
	}
	for _, s := range append(secrets, token, pat, oauthtest.Email) {
		if strings.Contains(logs, s) {
			t.Fatalf("logs contain a test value %q", s)
		}
	}
}

// uso_runtime and actividad_runtime (LABSMW-216): no agent, runtime, model or
// body of Multica in the logs, also when Multica fails with them in the body.
func TestRuntimeUseLogsNeverContainMulticaData(t *testing.T) {
	e := newEnvLog(t, true)
	fake := e.linking.Fake
	fake.AddUser(oauthtest.Email, multicatest.Workspace{ID: "ws-1", Name: "Acme", Slug: "acme", IssuePrefix: "MW"})
	fake.AddAgent("ws-1", "agent-1", "Ingeniero")
	fake.AddRuntime("ws-1", "runtime-1", "Laptop de Ana")
	fake.AddUse("ws-1", multicatest.Use{At: time.Now(), Agent: "agent-1", Runtime: "runtime-1", Provider: "claude", Model: "SECRET-MODEL", Input: 5, Runs: 1})
	token := e.signer.Token("user-a", nil)
	cs, err := mcp.NewClient(&mcp.Implementation{Name: "t", Version: "1"}, nil).Connect(context.Background(),
		&mcp.StreamableClientTransport{Endpoint: e.public.URL + "/mcp",
			HTTPClient: &http.Client{Transport: bearer{token}, Timeout: 10 * time.Second}}, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer cs.Close()
	callT := func(name string, args map[string]any) *mcp.CallToolResult {
		t.Helper()
		res, err := cs.CallTool(context.Background(), &mcp.CallToolParams{Name: name, Arguments: args})
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		return res
	}
	callT("vincular_cuenta", map[string]any{})
	callT("confirmar_codigo", map[string]any{"codigo": fake.Code(oauthtest.Email)})
	pat := fake.PATs()[0]
	secrets := []string{"Ingeniero", "agent-1", "runtime-1", "Laptop de Ana", "SECRET-MODEL", "Zona/Secreta"}
	body := `{"error":"` + strings.Join(secrets, " ") + " " + pat + `"}`

	if res := callT("uso_runtime", map[string]any{}); res.IsError || !strings.Contains(res.Content[0].(*mcp.TextContent).Text, "SECRET-MODEL") {
		t.Fatalf("error: %+v", res.Content[0])
	}
	callT("uso_runtime", map[string]any{"zona_horaria": "Zona/Secreta"})
	var wants []string
	for _, r := range []struct {
		tool, pattern, route string
		args                 map[string]any
	}{
		{"uso_runtime", "GET /api/dashboard/usage/daily", "/api/dashboard/usage/daily", map[string]any{}},
		{"uso_runtime", "GET /api/dashboard/usage/by-agent", "/api/dashboard/usage/by-agent", map[string]any{"agente": "Ingeniero"}},
		{"actividad_runtime", "GET /api/runtimes", "/api/runtimes", map[string]any{}},
		{"actividad_runtime", "GET /api/runtimes/{id}/usage/by-hour", "/api/runtimes/{id}/usage/by-hour", map[string]any{}},
	} {
		for _, f := range []struct {
			status int
			body   string
		}{{403, body}, {400, body}, {200, body[:len(body)-1]}} {
			fake.FailNext(r.pattern, f.status, f.body)
			if res := callT(r.tool, r.args); !res.IsError {
				t.Errorf("%s with %s %d: no error", r.tool, r.pattern, f.status)
			}
		}
		wants = append(wants, `"tool":"`+r.tool+`"`, `"multica_route":"`+r.route+`"`)
	}

	logs := e.logs.String()
	for _, want := range wants {
		if !strings.Contains(logs, want) {
			t.Fatalf("logs do not contain %s (the test needs real log lines):\n%s", want, logs)
		}
	}
	for _, s := range append(secrets, token, pat, oauthtest.Email) {
		if strings.Contains(logs, s) {
			t.Fatalf("logs contain a test value %q", s)
		}
	}
}

// listar_squads, listar_autopilots, listar_runtimes and resumen_workspace
// (LABSMW-217): no field of Multica in the logs, also when Multica fails with
// them in the body.
func TestOverviewLogsNeverContainMulticaData(t *testing.T) {
	e := newEnvLog(t, true)
	fake := e.linking.Fake
	user := fake.AddUser(oauthtest.Email, multicatest.Workspace{ID: "ws-1", Name: "Acme", Slug: "acme", IssuePrefix: "MW"})
	fake.AddMember("ws-1", user, "Ana Pérez")
	fake.AddAgent("ws-1", "agent-1", "Ingeniero")
	fake.AddSquad("ws-1", "squad-1", "Equipo", "agent-1")
	fake.SetSquadJSON("ws-1", "squad-1", map[string]any{"instructions": "SECRET-INSTRUCTIONS"})
	fake.AddRuntime("ws-1", "runtime-1", "Laptop")
	fake.SetRuntimeJSON("ws-1", "runtime-1", map[string]any{"owner_id": user, "device_info": "SECRET-DEVICE", "daemon_id": "SECRET-DAEMON",
		"metadata": map[string]any{"k": "SECRET-METADATA"}, "launch_header": "SECRET-HEADER"})
	fake.AddAutopilot("ws-1", map[string]any{"id": "autopilot-1", "title": "Informe", "status": "active", "assignee_type": "agent", "assignee_id": "agent-1",
		"description": "SECRET-PROMPT", "issue_title_template": "SECRET-TEMPLATE", "trigger_kinds": []string{"schedule", "webhook"}},
		map[string]any{"kind": "schedule", "enabled": true, "cron_expression": "7 9 * * 1", "timezone": "UTC"},
		map[string]any{"kind": "webhook", "enabled": true, "webhook_token": "SECRET-TOKEN", "webhook_path": "/SECRET-PATH",
			"webhook_url": "https://SECRET-URL", "signing_secret_hint": "SECRET-HINT"})
	fake.AddIssue("ws-1", multicatest.Issue{Title: "SECRET-TITLE"})
	token := e.signer.Token("user-a", nil)
	cs, err := mcp.NewClient(&mcp.Implementation{Name: "t", Version: "1"}, nil).Connect(context.Background(),
		&mcp.StreamableClientTransport{Endpoint: e.public.URL + "/mcp",
			HTTPClient: &http.Client{Transport: bearer{token}, Timeout: 10 * time.Second}}, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer cs.Close()
	callT := func(name string) *mcp.CallToolResult {
		t.Helper()
		res, err := cs.CallTool(context.Background(), &mcp.CallToolParams{Name: name, Arguments: map[string]any{}})
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		return res
	}
	callT("vincular_cuenta")
	if _, err := cs.CallTool(context.Background(), &mcp.CallToolParams{Name: "confirmar_codigo",
		Arguments: map[string]any{"codigo": fake.Code(oauthtest.Email)}}); err != nil {
		t.Fatal(err)
	}
	pat := fake.PATs()[0]
	secrets := []string{"SECRET", "Ana Pérez", "Ingeniero", "agent-1", "Equipo", "squad-1", "Laptop", "runtime-1", "Informe", "autopilot-1", "7 9 * * 1", "Acme"}
	body := `{"error":"` + strings.Join(secrets, " ") + " " + pat + `"}`

	for _, tool := range []string{"listar_squads", "listar_autopilots", "listar_runtimes", "resumen_workspace"} {
		res := callT(tool)
		b, _ := json.Marshal(res)
		if res.IsError || strings.Contains(string(b), "SECRET") {
			t.Fatalf("%s: %s", tool, b)
		}
	}
	var wants []string
	for _, r := range []struct {
		tool, pattern, route string
		extra                bool // the tool answers without this read
	}{
		{"listar_squads", "GET /api/squads", "/api/squads", false},
		{"listar_squads", "GET /api/agents", "/api/agents", true},
		{"listar_autopilots", "GET /api/autopilots", "/api/autopilots", false},
		{"listar_autopilots", "GET /api/autopilots/{id}", "/api/autopilots/{id}", true},
		{"listar_runtimes", "GET /api/runtimes", "/api/runtimes", false},
		{"listar_runtimes", "GET /api/workspaces/{wsid}/members", "/api/workspaces/{id}/members", true},
		{"resumen_workspace", "GET /api/dashboard/runtime/daily", "/api/dashboard/runtime/daily", false},
		{"resumen_workspace", "GET /api/dashboard/usage/daily", "/api/dashboard/usage/daily", false},
		{"resumen_workspace", "POST /api/issues/table/facets", "/api/issues/table/facets", false},
	} {
		for _, f := range []struct {
			status int
			body   string
		}{{403, body}, {400, body}, {200, body[:len(body)-1]}} {
			fake.FailNext(r.pattern, f.status, f.body)
			if res := callT(r.tool); res.IsError == r.extra {
				t.Errorf("%s with %s %d: error %v", r.tool, r.pattern, f.status, res.IsError)
			}
		}
		wants = append(wants, `"tool":"`+r.tool+`"`, `"multica_route":"`+r.route+`"`)
	}

	logs := e.logs.String()
	for _, want := range wants {
		if !strings.Contains(logs, want) {
			t.Fatalf("logs do not contain %s (the test needs real log lines):\n%s", want, logs)
		}
	}
	for _, s := range append(secrets, token, pat, oauthtest.Email) {
		if strings.Contains(logs, s) {
			t.Fatalf("logs contain a test value %q", s)
		}
	}
}
