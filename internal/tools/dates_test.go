package tools_test

import (
	"encoding/base64"
	"encoding/json"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/Mikroways/multica-mcp/internal/multica/multicatest"
)

const (
	tableRows   = "POST /api/issues/table/rows"
	tableFacets = "POST /api/issues/table/facets"
)

// at is a time of the week of the tests (December 2026, UTC).
func at(day, hour int) time.Time { return time.Date(2026, 12, day, hour, 0, 0, 0, time.UTC) }

// weekEnv is newIssueEnv (MW-1 and MW-2, created on December 1) plus:
//   - MW-3: "Semana A", pendiente, created on Dec 2, updated on Dec 8.
//   - MW-4: "Semana B", en curso, created on Dec 9, assigned to the squad Equipo, in proj-1.
//   - MW-5: "Semana C", hecho, created and updated on Dec 10.
//   - MW-6: "Custom", status "qa" (a custom status of the started category), created on Dec 11.
func weekEnv(t *testing.T) *env {
	t.Helper()
	e := newIssueEnv(t, mode{})
	e.fake.AddStatus("ws-1", multicatest.Status{Key: "qa", Name: "QA", Behavior: "in_progress"})
	e.fake.AddIssue("ws-1", multicatest.Issue{Title: "Semana A", CreatedAt: at(2, 10), UpdatedAt: at(8, 12)})
	e.fake.AddIssue("ws-1", multicatest.Issue{Title: "Semana B", Status: "in_progress", AssigneeType: "squad",
		AssigneeID: "squad-1", ProjectID: "proj-1", CreatedAt: at(9, 15)})
	e.fake.AddIssue("ws-1", multicatest.Issue{Title: "Semana C", Status: "done", CreatedAt: at(10, 8)})
	e.fake.AddIssue("ws-1", multicatest.Issue{Title: "Custom", Status: "qa", CreatedAt: at(11, 8)})
	return e
}

// lastTableQuery returns the last "query" sent to the issue table.
func lastTableQuery(t *testing.T, e *env) map[string]any {
	t.Helper()
	qs := e.fake.TableQueries()
	if len(qs) == 0 {
		t.Fatal("no table query")
	}
	var m map[string]any
	if err := json.Unmarshal(qs[len(qs)-1], &m); err != nil {
		t.Fatal(err)
	}
	return m
}

func issueAt(t *testing.T, st map[string]any, i int) map[string]any {
	t.Helper()
	l, _ := st["issues"].([]any)
	if i >= len(l) {
		t.Fatalf("no issue %d in %v", i, st)
	}
	return l[i].(map[string]any)
}

// Every issue of listar_issues has the dates, the project and the assignee.
func TestListIssuesHasDatesProjectAndAssignee(t *testing.T) {
	e := newIssueEnv(t, mode{})
	text, isErr, st := e.tool(t, "listar_issues", map[string]any{})
	if isErr {
		t.Fatal(text)
	}
	// The old start of the line stays.
	contains(t, text,
		"- MW-2: API (en curso), asignado a Ingeniero (agente), actualizado 2026-12-01 09:01 UTC.",
		"- MW-1: Login (pendiente), asignado a Ana Pérez (persona), proyecto Multica MCP, actualizado 2026-12-01 09:00 UTC.")
	api, login := issueAt(t, st, 0), issueAt(t, st, 1)
	want := map[string]any{"identificador": "MW-2", "estado": "in_progress", "actualizado": "2026-12-01T09:01:00Z",
		"creado": "2026-12-01T09:01:00Z", "asignado": "Ingeniero", "tipo_asignado": "agente"}
	for k, v := range want {
		if api[k] != v {
			t.Errorf("MW-2 %s = %v, want %v", k, api[k], v)
		}
	}
	if _, ok := api["proyecto"]; ok {
		t.Errorf("MW-2 has no project: %v", api)
	}
	if login["proyecto"] != "Multica MCP" || login["asignado"] != "Ana Pérez" || login["tipo_asignado"] != "persona" {
		t.Errorf("MW-1: %v", login)
	}
	// Without a date filter, listar_issues uses GET /api/issues, as before.
	if e.fake.Calls(tableRows) != 0 || e.fake.Calls("GET /api/issues") != 1 {
		t.Errorf("calls: table %d, list %d", e.fake.Calls(tableRows), e.fake.Calls("GET /api/issues"))
	}
}

func TestListIssuesSquadAndNoAssignee(t *testing.T) {
	e := weekEnv(t)
	text, _, st := e.tool(t, "listar_issues", map[string]any{"estado": "todos"})
	contains(t, text, "- MW-4: Semana B (en curso), asignado a Equipo (squad), proyecto Multica MCP, actualizado 2026-12-09 15:00 UTC.",
		"- MW-3: Semana A (pendiente), sin asignar, actualizado 2026-12-08 12:00 UTC.")
	for i := range list(st, "issues") {
		is := issueAt(t, st, i)
		if is["identificador"] == "MW-3" {
			if _, ok := is["asignado"]; ok {
				t.Errorf("MW-3 has no assignee: %v", is)
			}
			if _, ok := is["tipo_asignado"]; ok {
				t.Errorf("MW-3 has no assignee type: %v", is)
			}
		}
	}
	// With a project filter, the line does not repeat the project.
	text, _, _ = e.tool(t, "listar_issues", map[string]any{"proyecto": "multica"})
	contains(t, text, "- MW-4: Semana B (en curso), asignado a Equipo (squad), actualizado")
	if strings.Contains(text, ", proyecto ") {
		t.Errorf("the line repeats the project: %q", text)
	}
}

func TestListIssuesUpdatedInARange(t *testing.T) {
	e := weekEnv(t)
	text, isErr, st := e.tool(t, "listar_issues", map[string]any{
		"fecha": "actualizado", "desde": "2026-12-06T21:00:00-03:00", "hasta": "2026-12-14T00:00:00Z"})
	if isErr {
		t.Fatal(text)
	}
	contains(t, text, "Hay 3 issues abiertos actualizados entre 2026-12-07 00:00 UTC y 2026-12-14 00:00 UTC.",
		"- MW-6: Custom (QA)", "- MW-4: Semana B (en curso)", "- MW-3: Semana A (pendiente)")
	if strings.Contains(text, "MW-5") || strings.Contains(text, "MW-1:") {
		t.Errorf("issues out of the filter: %q", text)
	}
	page(t, st, 1, 3, false)
	if c, ok := st["cursor"]; ok {
		t.Errorf("one page has no cursor: %v", c)
	}
	q := lastTableQuery(t, e)
	f := q["filters"].(map[string]any)
	date := f["date"].(map[string]any)
	if date["field"] != "updated_at" || date["start"] != "2026-12-07T00:00:00Z" || date["end"] != "2026-12-14T00:00:00Z" {
		t.Errorf("date filter: %v", date)
	}
	// "abiertos" are the unstarted and started statuses, also the custom ones.
	statuses := fmt.Sprint(f["statuses"])
	for _, s := range []string{"backlog", "todo", "in_progress", "in_review", "blocked", "qa"} {
		if !strings.Contains(statuses, s) {
			t.Errorf("statuses %s has no %s", statuses, s)
		}
	}
	if strings.Contains(statuses, "done") || strings.Contains(statuses, "cancelled") {
		t.Errorf("statuses %s has closed ones", statuses)
	}
	if e.fake.Calls("GET /api/issues") != 0 {
		t.Error("the date filter used GET /api/issues")
	}
}

func TestListIssuesCreatedAndOpenRanges(t *testing.T) {
	e := weekEnv(t)
	text, _, _ := e.tool(t, "listar_issues", map[string]any{"fecha": "creados", "desde": "2026-12-09T00:00:00Z", "estado": "todos"})
	contains(t, text, "Hay 3 issues creados desde 2026-12-09 00:00 UTC.", "MW-4", "MW-5", "MW-6")
	date := lastTableQuery(t, e)["filters"].(map[string]any)["date"].(map[string]any)
	// Multica needs both ends: an open end is a fixed far date.
	if date["field"] != "created_at" || date["start"] != "2026-12-09T00:00:00Z" || date["end"] != "9999-12-31T23:59:59Z" {
		t.Errorf("date filter: %v", date)
	}
	// The created date goes in the line.
	contains(t, text, "- MW-5: Semana C (hecho), sin asignar, creado 2026-12-10 08:00 UTC.")

	// Without "fecha", the filter is the update date.
	text, _, _ = e.tool(t, "listar_issues", map[string]any{"hasta": "2026-12-02T00:00:00Z"})
	contains(t, text, "Hay 2 issues abiertos actualizados hasta 2026-12-02 00:00 UTC.", "MW-1", "MW-2")
	date = lastTableQuery(t, e)["filters"].(map[string]any)["date"].(map[string]any)
	if date["field"] != "updated_at" || date["start"] != "1970-01-01T00:00:00Z" {
		t.Errorf("date filter: %v", date)
	}

	text, _, _ = e.tool(t, "listar_issues", map[string]any{"fecha": "creado", "desde": "2026-12-11T00:00:00Z",
		"asignado": "yo", "estado": "todos"})
	contains(t, text, "No hay issues creados desde 2026-12-11 00:00 UTC.", "asignado a Usuario")
}

func TestListIssuesDateErrors(t *testing.T) {
	e := weekEnv(t)
	for _, tc := range []struct {
		args map[string]any
		want string
	}{
		{map[string]any{"fecha": "actualizado"}, "Decí desde cuándo, hasta cuándo o las dos."},
		{map[string]any{"fecha": "actualizado y creado", "desde": "2026-12-01T00:00:00Z"},
			"Multica filtra por una sola fecha por consulta: actualizado o creado."},
		{map[string]any{"fecha": "ayer", "desde": "2026-12-01T00:00:00Z"}, "No conozco esa fecha. Usá actualizado o creado."},
		{map[string]any{"desde": "7 de diciembre"}, "La fecha desde no es válida. Usá RFC 3339 con zona, por ejemplo 2026-12-07T00:00:00-03:00."},
		{map[string]any{"hasta": "2026-12-07"}, "La fecha hasta no es válida."},
		{map[string]any{"desde": "2026-12-07T00:00:00Z", "hasta": "2026-12-07T00:00:00Z"}, "La fecha desde tiene que ser anterior a hasta."},
	} {
		text, isErr, _ := e.tool(t, "listar_issues", tc.args)
		if isErr || !strings.Contains(text, tc.want) {
			t.Errorf("%v: %q (error %v), want %q", tc.args, text, isErr, tc.want)
		}
	}
	if n := e.fake.Calls(tableRows); n != 0 {
		t.Errorf("%d table calls after errors", n)
	}
}

func TestListIssuesDatePagesWithCursor(t *testing.T) {
	e := weekEnv(t)
	for i := range 23 {
		e.fake.AddIssue("ws-1", multicatest.Issue{Title: fmt.Sprintf("Extra %d", i), CreatedAt: at(12, 0).Add(time.Duration(i) * time.Minute)})
	}
	args := map[string]any{"fecha": "actualizado", "desde": "2026-12-07T00:00:00Z"}
	text, _, st := e.tool(t, "listar_issues", args)
	if len(items(text)) != 20 {
		t.Fatalf("page 1: %q", text)
	}
	contains(t, text, "Hay 26 issues abiertos actualizados desde 2026-12-07 00:00 UTC.", "\nHay 6 más. Pedí la página 2 con el cursor.")
	page(t, st, 1, 26, true)
	cursor, _ := st["cursor"].(string)
	if cursor == "" {
		t.Fatalf("no cursor: %v", st)
	}

	args["cursor"] = cursor
	text, isErr, st := e.tool(t, "listar_issues", args)
	if isErr || len(items(text)) != 6 {
		t.Fatalf("page 2: %q", text)
	}
	// Multica gives the total only on page 1: the cursor keeps it.
	contains(t, text, "Hay 26 issues abiertos actualizados desde 2026-12-07 00:00 UTC. Página 2.", "- MW-3: Semana A")
	noMore(t, text)
	page(t, st, 2, 26, false)
	if _, ok := st["cursor"]; ok {
		t.Errorf("the last page has a cursor: %v", st)
	}

	// A cursor with other filters.
	text, _, _ = e.tool(t, "listar_issues", map[string]any{"fecha": "creado", "desde": "2026-12-07T00:00:00Z", "cursor": cursor})
	contains(t, text, "Ese cursor es de otra consulta. Mandá los mismos filtros o pedí la página 1.")
	// A bad cursor.
	text, _, _ = e.tool(t, "listar_issues", map[string]any{"fecha": "actualizado", "desde": "2026-12-07T00:00:00Z", "cursor": "no-es-un-cursor"})
	contains(t, text, "Ese cursor no sirve. Pedí la página 1.")
	// A page number without cursor.
	text, _, st = e.tool(t, "listar_issues", map[string]any{"fecha": "actualizado", "desde": "2026-12-07T00:00:00Z", "pagina": 2})
	contains(t, text, "Con filtro de fecha, la página siguiente se pide con el cursor de la respuesta anterior.")
	if list(st, "issues") != 0 {
		t.Errorf("issues without cursor: %v", st)
	}
}

// Without a date, the cursor is the next page number.
func TestListIssuesCursorWithoutDate(t *testing.T) {
	e := newIssueEnv(t, mode{})
	for i := range 25 {
		e.fake.AddIssue("ws-1", multicatest.Issue{Title: fmt.Sprintf("Extra %d", i)})
	}
	_, _, st := e.tool(t, "listar_issues", map[string]any{})
	cursor, _ := st["cursor"].(string)
	if cursor == "" {
		t.Fatalf("no cursor: %v", st)
	}
	text, _, st := e.tool(t, "listar_issues", map[string]any{"cursor": cursor})
	contains(t, text, "Hay 27 issues abiertos. Página 2.", "- MW-1: Login")
	page(t, st, 2, 27, false)
	text, _, _ = e.tool(t, "listar_issues", map[string]any{"cursor": cursor, "estado": "en curso"})
	contains(t, text, "Ese cursor es de otra consulta.")
}

// A table query that gets a 5xx tries again.
func TestListIssuesByDateRetries(t *testing.T) {
	e := weekEnv(t)
	e.fake.FailNext(tableRows, 503, "")
	text, isErr, _ := e.tool(t, "listar_issues", map[string]any{"desde": "2026-12-07T00:00:00Z"})
	if isErr || !strings.Contains(text, "Hay 3 issues abiertos") {
		t.Fatalf("%q (error %v)", text, isErr)
	}
	e.fake.FailRead(tableRows, 503, "")
	text, isErr, _ = e.tool(t, "listar_issues", map[string]any{"desde": "2026-12-07T00:00:00Z"})
	if !isErr || text != "Multica no responde. Probá en un rato." {
		t.Fatalf("%q (error %v)", text, isErr)
	}
}

func TestContarIssues(t *testing.T) {
	e := weekEnv(t)
	text, isErr, st := e.tool(t, "contar_issues", map[string]any{})
	if isErr {
		t.Fatal(text)
	}
	contains(t, text, "Hay 6 issues en total. Por estado:", "Workspace: Acme.",
		"- pendiente: 2", "- en curso: 2", "- hecho: 1", "- QA: 1")
	if st["total"] != float64(6) || st["agrupar_por"] != "estado" || list(st, "grupos") != 4 {
		t.Fatalf("out %v", st)
	}
	g := st["grupos"].([]any)[0].(map[string]any)
	if g["cantidad"] != float64(2) || g["clave"] == "" || g["nombre"] == "" {
		t.Errorf("group %v", g)
	}
	// Only numbers and names: no titles.
	for _, title := range []string{"Login", "API", "Semana", "Custom"} {
		if strings.Contains(text, title) {
			t.Errorf("the count shows a title: %q", text)
		}
	}
	if e.fake.Calls("GET /api/issues") != 0 || e.fake.Calls(tableRows) != 0 || e.fake.Calls(tableFacets) != 1 {
		t.Errorf("calls: list %d rows %d facets %d", e.fake.Calls("GET /api/issues"), e.fake.Calls(tableRows), e.fake.Calls(tableFacets))
	}

	text, _, st = e.tool(t, "contar_issues", map[string]any{"agrupar_por": "asignado"})
	contains(t, text, "Hay 6 issues en total. Por asignado:", "- sin asignar: 3", "- Ana Pérez (persona): 1",
		"- Ingeniero (agente): 1", "- Equipo (squad): 1")
	text, _, _ = e.tool(t, "contar_issues", map[string]any{"agrupar_por": "tipo de asignado"})
	contains(t, text, "Por tipo de asignado:", "- sin asignar: 3", "- persona: 1", "- agente: 1", "- squad: 1")
	text, _, _ = e.tool(t, "contar_issues", map[string]any{"agrupar_por": "proyectos"})
	contains(t, text, "Por proyecto:", "- sin proyecto: 4", "- Multica MCP: 2")
	_ = st
}

func TestContarIssuesWithDate(t *testing.T) {
	e := weekEnv(t)
	text, _, st := e.tool(t, "contar_issues", map[string]any{"fecha": "creado", "desde": "2026-12-09T00:00:00Z", "hasta": "2026-12-11T00:00:00Z"})
	contains(t, text, "Hay 2 issues creados entre 2026-12-09 00:00 UTC y 2026-12-11 00:00 UTC. Por estado:", "- en curso: 1", "- hecho: 1")
	if st["total"] != float64(2) || st["desde"] != "2026-12-09T00:00:00Z" || st["hasta"] != "2026-12-11T00:00:00Z" || st["fecha"] != "creado" {
		t.Errorf("out %v", st)
	}
	date := lastTableQuery(t, e)["filters"].(map[string]any)["date"].(map[string]any)
	if date["field"] != "created_at" {
		t.Errorf("date %v", date)
	}
	text, _, _ = e.tool(t, "contar_issues", map[string]any{"desde": "2027-01-01T00:00:00Z"})
	contains(t, text, "No hay issues actualizados desde 2027-01-01 00:00 UTC.")
	text, _, _ = e.tool(t, "contar_issues", map[string]any{"agrupar_por": "prioridad"})
	contains(t, text, "No puedo agrupar por eso. Usá estado, asignado, tipo de asignado o proyecto.")
	text, _, _ = e.tool(t, "contar_issues", map[string]any{"fecha": "creado"})
	contains(t, text, "Decí desde cuándo, hasta cuándo o las dos.")
}

// A count with many groups shows 20 lines and says how many are left.
func TestContarIssuesManyGroups(t *testing.T) {
	e := newIssueEnv(t, mode{})
	for i := range 25 {
		id := fmt.Sprintf("proj-x%d", i)
		e.fake.AddProject("ws-1", id, fmt.Sprintf("P%02d", i))
		e.fake.AddIssue("ws-1", multicatest.Issue{Title: "x", ProjectID: id})
	}
	text, _, st := e.tool(t, "contar_issues", map[string]any{"agrupar_por": "proyecto"})
	voiceReady(t, text)
	// 27 groups of one issue: Multica MCP, P00 to P24 and "sin proyecto".
	contains(t, text, "Hay 27 issues en total. Por proyecto:", "- Multica MCP: 1", "- P18: 1", "\nY 7 grupos más, con 7 issues.")
	if list(st, "grupos") != 27 {
		t.Errorf("%d groups", list(st, "grupos"))
	}
}

// The new tools are in the list, read-only, with the documented parameters.
func TestDateToolsSchema(t *testing.T) {
	e := newIssueEnv(t, mode{})
	res, err := e.cs.ListTools(t.Context(), nil)
	if err != nil {
		t.Fatal(err)
	}
	found := 0
	for _, tool := range res.Tools {
		in, _ := tool.InputSchema.(map[string]any)
		props, _ := in["properties"].(map[string]any)
		out, _ := tool.OutputSchema.(map[string]any)
		outProps, _ := out["properties"].(map[string]any)
		switch tool.Name {
		case "listar_issues":
			found++
			for _, k := range []string{"fecha", "desde", "hasta", "cursor", "pagina", "estado", "asignado", "proyecto"} {
				if _, ok := props[k]; !ok {
					t.Errorf("listar_issues has no %s", k)
				}
			}
			if _, ok := outProps["cursor"]; !ok {
				t.Error("listar_issues output has no cursor")
			}
		case "contar_issues":
			found++
			for _, k := range []string{"workspace", "agrupar_por", "fecha", "desde", "hasta"} {
				if _, ok := props[k]; !ok {
					t.Errorf("contar_issues has no %s", k)
				}
			}
			if tool.Annotations == nil || !tool.Annotations.ReadOnlyHint {
				t.Error("contar_issues is not read-only")
			}
			if !strings.Contains(tool.Description, "sin títulos") {
				t.Errorf("description %q", tool.Description)
			}
		}
	}
	if found != 2 {
		t.Fatalf("found %d tools", found)
	}
}

// A directory that fails is read once per call: the names fall back, and
// Multica does not get one read per issue.
func TestNamesFailOncePerCall(t *testing.T) {
	e := newIssueEnv(t, mode{})
	for i := range 20 {
		e.fake.AddIssue("ws-1", multicatest.Issue{Title: fmt.Sprintf("Extra %d", i), AssigneeType: "member", AssigneeID: e.user, ProjectID: "proj-1"})
	}
	for range 100 {
		e.fake.FailNext("GET /api/workspaces/{wsid}/members", 503, "")
		e.fake.FailNext("GET /api/projects", 503, "")
	}
	text, isErr, _ := e.tool(t, "listar_issues", map[string]any{})
	if isErr {
		t.Fatal(text)
	}
	contains(t, text, "asignado a una persona (persona), proyecto un proyecto")
	if m, p := e.fake.Calls("GET /api/workspaces/{wsid}/members"), e.fake.Calls("GET /api/projects"); m > 3 || p > 3 {
		t.Fatalf("%d reads of members and %d of projects in one call", m, p)
	}
}

// From page 2, the total comes from Multica (table/facets), not from the
// cursor: a cursor with another total does not change it, and a new issue
// counts.
func TestListIssuesDateTotalOnEveryPage(t *testing.T) {
	e := weekEnv(t)
	for i := range 23 {
		e.fake.AddIssue("ws-1", multicatest.Issue{Title: fmt.Sprintf("Extra %d", i), CreatedAt: at(12, 0).Add(time.Duration(i) * time.Minute)})
	}
	args := map[string]any{"fecha": "actualizado", "desde": "2026-12-07T00:00:00Z"}
	_, _, st := e.tool(t, "listar_issues", args)
	page(t, st, 1, 26, true)
	if n := e.fake.Calls(tableFacets); n != 0 {
		t.Fatalf("page 1 counted with facets: %d", n)
	}
	cursor, _ := st["cursor"].(string)
	// A cursor with a changed total.
	b, err := base64.RawURLEncoding.DecodeString(cursor)
	if err != nil {
		t.Fatal(err)
	}
	var c map[string]any
	_ = json.Unmarshal(b, &c)
	c["t"] = -5
	b, _ = json.Marshal(c)
	// A new issue in the range, the oldest one: it goes on page 2.
	e.fake.AddIssue("ws-1", multicatest.Issue{Title: "Nuevo", CreatedAt: at(7, 1)})

	args["cursor"] = base64URL(b)
	text, isErr, st := e.tool(t, "listar_issues", args)
	if isErr || len(items(text)) != 7 {
		t.Fatalf("page 2: %q (error %v)", text, isErr)
	}
	contains(t, text, "Hay 27 issues abiertos actualizados desde 2026-12-07 00:00 UTC. Página 2.", "Nuevo")
	page(t, st, 2, 27, false)
	if n := e.fake.Calls(tableFacets); n != 1 {
		t.Fatalf("%d facet calls, want 1", n)
	}
	q := lastTableQuery(t, e)
	if fmt.Sprint(q["filters"].(map[string]any)["date"]) == "" {
		t.Fatalf("the count has no date filter: %v", q)
	}
}

// Assignees without a name (for example, a removed member) are one line per
// type, and an unknown assignee type is "otro", not "sin asignar".
func TestContarIssuesUnknownAssignees(t *testing.T) {
	e := newIssueEnv(t, mode{})
	e.fake.AddIssue("ws-1", multicatest.Issue{Title: "x", AssigneeType: "member", AssigneeID: "gone-1"})
	e.fake.AddIssue("ws-1", multicatest.Issue{Title: "y", AssigneeType: "member", AssigneeID: "gone-2"})
	e.fake.AddIssue("ws-1", multicatest.Issue{Title: "z", AssigneeType: "robot", AssigneeID: "r-1"})
	text, _, st := e.tool(t, "contar_issues", map[string]any{"agrupar_por": "asignado"})
	contains(t, text, "- una persona (persona): 2", "- otro: 1", "- Ana Pérez (persona): 1", "- Ingeniero (agente): 1")
	if strings.Contains(text, "sin asignar") {
		t.Errorf("unknown types are not unassigned: %q", text)
	}
	if list(st, "grupos") != 4 {
		t.Errorf("groups %v", st["grupos"])
	}
	text, _, _ = e.tool(t, "contar_issues", map[string]any{"agrupar_por": "tipo_asignado"})
	contains(t, text, "- persona: 3", "- otro: 1", "- agente: 1")
}

func base64URL(b []byte) string { return base64.RawURLEncoding.EncodeToString(b) }
