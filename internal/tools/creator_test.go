package tools_test

import (
	"encoding/json"
	"fmt"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/Mikroways/multica-mcp/internal/multica/multicatest"
)

const commentsRoute = "GET /api/issues/{id}/comments"

// zeroUUID is the author ID of a system comment in Multica.
const zeroUUID = "00000000-0000-0000-0000-000000000000"

// authorEnv is newIssueEnv plus MW-3 "Informe": created by José on Dec 2,
// updated on Dec 8, in the project Multica MCP and assigned to Ingeniero.
// Its comments, by thread:
//   - c-1 (Dec 3, José), with the replies c-2 (Dec 4, deleted, with the
//     reply c-5) and c-5 (Dec 7, Ingeniero).
//   - c-3 (Dec 5, Ana).
//   - c-4 (Dec 6, system).
func authorEnv(t *testing.T) *env {
	t.Helper()
	e := newIssueEnv(t, mode{})
	is := e.fake.AddIssue("ws-1", multicatest.Issue{Title: "Informe", Description: "Medir la adopción.\nPor semana.",
		CreatorType: "member", CreatorID: "user-jose", AssigneeType: "agent", AssigneeID: "agent-1", ProjectID: "proj-1",
		CreatedAt: at(2, 10), UpdatedAt: at(8, 12)})
	for _, c := range []multicatest.Comment{
		{ID: "c-1", AuthorType: "member", AuthorID: "user-jose", Content: "Uno", CreatedAt: at(3, 10)},
		{ID: "c-2", AuthorType: "member", AuthorID: "user-jose", ParentID: "c-1", Deleted: true, CreatedAt: at(4, 10)},
		{ID: "c-3", AuthorType: "member", AuthorID: e.user, Content: "Tres", CreatedAt: at(5, 10)},
		{ID: "c-4", AuthorType: "system", AuthorID: zeroUUID, Content: "Cuatro", CreatedAt: at(6, 10)},
		{ID: "c-5", AuthorType: "agent", AuthorID: "agent-1", ParentID: "c-2", Content: "Cinco", CreatedAt: at(7, 10)},
	} {
		c.IssueID = is.ID
		e.fake.AddComment("ws-1", c)
	}
	return e
}

// commentTexts returns the content of the comments in the structured output.
func commentTexts(st map[string]any) string {
	var out []string
	l, _ := st["comentarios"].([]any)
	for _, c := range l {
		out = append(out, c.(map[string]any)["contenido"].(string))
	}
	return strings.Join(out, " ")
}

// The structured output of ver_issue has the data of the text, and the IDs.
func TestViewIssueStructuredOutput(t *testing.T) {
	e := authorEnv(t)
	text, isErr, st := e.tool(t, "ver_issue", map[string]any{"issue": "MW-3"})
	if isErr {
		t.Fatal(text)
	}
	want := map[string]any{
		"aviso": fixedLine, "workspace_id": "ws-1", "id": st["id"], "identificador": "MW-3",
		"titulo": "Informe", "estado": "todo",
		"asignado": "Ingeniero", "asignado_tipo": "agent", "asignado_id": "agent-1",
		"creador":     map[string]any{"tipo": "persona", "nombre": "José Gómez", "id": "user-jose"},
		"creado":      "2026-12-02T10:00:00Z",
		"actualizado": "2026-12-08T12:00:00Z",
		"proyecto":    map[string]any{"nombre": "Multica MCP", "id": "proj-1"},
		"descripcion": "Medir la adopción. Por semana.",
		"comentarios": []any{
			map[string]any{"id": "c-4", "autor": map[string]any{"tipo": "sistema"}, "fecha": "2026-12-06T10:00:00Z", "contenido": "Cuatro"},
			map[string]any{"id": "c-5", "autor": map[string]any{"tipo": "agente", "nombre": "Ingeniero", "id": "agent-1"},
				"fecha": "2026-12-07T10:00:00Z", "contenido": "Cinco"},
		},
		"hay_comentarios_anteriores": true,
	}
	if !reflect.DeepEqual(st, want) {
		got, _ := json.MarshalIndent(st, "", " ")
		t.Errorf("structured: %s", got)
	}
	contains(t, text, "Datos del issue.\n"+fixedLine+"\nIssue: MW-3.",
		"\n- Título: Informe", "\n- Estado: pendiente. Asignado: Ingeniero.",
		"\n- Creado por José Gómez (persona), 2026-12-02 10:00 UTC. Actualizado: 2026-12-08 12:00 UTC.",
		"\n- Proyecto: Multica MCP.", "\n- Descripción: Medir la adopción. Por semana.",
		"\n- Comentario del sistema, 2026-12-06 10:00 UTC: Cuatro",
		"\n- Comentario de Ingeniero (agente), 2026-12-07 10:00 UTC: Cinco",
		"\nHay comentarios anteriores. Pedí más comentarios, hasta 50.")
	voiceReady(t, text)
}

func TestViewIssueCommentCount(t *testing.T) {
	e := authorEnv(t)
	for _, tc := range []struct {
		n    int
		want string
		more bool
	}{
		{0, "Cuatro Cinco", true}, // no value for many clients: the default
		{1, "Cinco", true},
		{3, "Tres Cuatro Cinco", true},
		{4, "Uno Tres Cuatro Cinco", false}, // the deleted one does not count
		{50, "Uno Tres Cuatro Cinco", false},
	} {
		text, _, st := e.tool(t, "ver_issue", map[string]any{"issue": "MW-3", "cantidad_comentarios": tc.n})
		if got := commentTexts(st); got != tc.want {
			t.Errorf("%d: %q, want %q", tc.n, got, tc.want)
		}
		if (st["hay_comentarios_anteriores"] == true) != tc.more || strings.Contains(text, "Hay comentarios anteriores") != tc.more {
			t.Errorf("%d: older comments: %v %q", tc.n, st["hay_comentarios_anteriores"], text)
		}
	}
	for _, n := range []int{-1, 51} {
		before := e.fake.Calls(commentsRoute)
		text, isErr, _ := e.tool(t, "ver_issue", map[string]any{"issue": "MW-3", "cantidad_comentarios": n})
		if isErr || text != "Puedo leer de 1 a 50 comentarios. Pedí otra cantidad." || e.fake.Calls(commentsRoute) != before {
			t.Errorf("%d: %q", n, text)
		}
	}
}

func TestViewIssueCommentsSince(t *testing.T) {
	e := authorEnv(t)
	view := func(from string, n int) (string, map[string]any) {
		t.Helper()
		text, isErr, st := e.tool(t, "ver_issue", map[string]any{"issue": "MW-3", "comentarios_desde": from, "cantidad_comentarios": n})
		if isErr {
			t.Fatal(text)
		}
		return text, st
	}
	// The start is in the range, with any time zone, as desde in listar_issues.
	if _, st := view("2026-12-05T07:00:00-03:00", 10); commentTexts(st) != "Tres Cuatro Cinco" || st["hay_comentarios_anteriores"] == true {
		t.Errorf("structured: %v", st)
	}
	if text, st := view("2026-12-05T10:00:00Z", 2); commentTexts(st) != "Cuatro Cinco" || st["hay_comentarios_anteriores"] != true {
		t.Errorf("more than the count: %v %q", st, text)
	}
	text, st := view("2026-12-09T00:00:00Z", 2)
	if l, ok := st["comentarios"].([]any); !ok || len(l) != 0 {
		t.Errorf("structured: %v", st)
	}
	contains(t, text, "\n- Sin comentarios desde 2026-12-09 00:00 UTC.")

	for _, bad := range []string{"ayer", "2026-12-05", "2026-12-05T10:00:00"} {
		text, _, _ := e.tool(t, "ver_issue", map[string]any{"issue": "MW-3", "comentarios_desde": bad})
		if want := "La fecha comentarios_desde no es válida. Usá RFC 3339 con zona, por ejemplo 2026-12-07T00:00:00-03:00."; text != want {
			t.Errorf("%s: %q", bad, text)
		}
	}
}

// The structured output has more text than the voice text, with a limit.
func TestViewIssueLongText(t *testing.T) {
	e := newIssueEnv(t, mode{})
	is := e.fake.AddIssue("ws-1", multicatest.Issue{Title: "Largo", Description: strings.Repeat("d", 5000)})
	e.fake.AddComment("ws-1", multicatest.Comment{IssueID: is.ID, AuthorType: "member", AuthorID: "user-jose", Content: strings.Repeat("c", 900)})
	e.fake.AddComment("ws-1", multicatest.Comment{IssueID: is.ID, AuthorType: "member", AuthorID: "user-jose", Content: strings.Repeat("c", 1100)})
	text, _, st := e.tool(t, "ver_issue", map[string]any{"issue": "MW-3"})
	if n := len([]rune(st["descripcion"].(string))); n != 4000 || st["descripcion_cortada"] != true {
		t.Errorf("description: %d characters, cut %v", n, st["descripcion_cortada"])
	}
	whole, cut := st["comentarios"].([]any)[0].(map[string]any), st["comentarios"].([]any)[1].(map[string]any)
	if n := len(whole["contenido"].(string)); n != 900 || whole["cortado"] != nil {
		t.Errorf("comment of 900: %d characters, cut %v", n, whole["cortado"])
	}
	if n := len([]rune(cut["contenido"].(string))); n != 1000 || cut["cortado"] != true {
		t.Errorf("comment of 1100: %d characters, cut %v", n, cut["cortado"])
	}
	for _, l := range strings.Split(text, "\n") {
		if len([]rune(l)) > 200 {
			t.Errorf("line too long for voice: %q", l)
		}
	}
}

// A name that the MCP cannot read is empty: the ID stays.
func TestViewIssueUnknownPeople(t *testing.T) {
	e := newIssueEnv(t, mode{})
	is := e.fake.AddIssue("ws-1", multicatest.Issue{Title: "Viejo", CreatorType: "agent", CreatorID: "agent-archived", ProjectID: "proj-archived"})
	e.fake.AddComment("ws-1", multicatest.Comment{IssueID: is.ID, AuthorType: "member", AuthorID: "user-gone", Content: "Chau"})
	e.fake.AddComment("ws-1", multicatest.Comment{IssueID: is.ID, AuthorType: "plugin", AuthorID: "plugin-1", Content: "Auto"})
	text, isErr, st := e.tool(t, "ver_issue", map[string]any{"issue": "MW-3"})
	if isErr {
		t.Fatal(text)
	}
	if want := map[string]any{"tipo": "agente", "id": "agent-archived"}; !reflect.DeepEqual(st["creador"], want) {
		t.Errorf("creador: %v", st["creador"])
	}
	if want := map[string]any{"id": "proj-archived"}; !reflect.DeepEqual(st["proyecto"], want) {
		t.Errorf("proyecto: %v", st["proyecto"])
	}
	contains(t, text, "- Creado por un agente, 2026-", "- Proyecto: un proyecto.", "- Comentario de una persona, 2026-", "- Comentario de un plugin, 2026-")
	if strings.Contains(text, "nadie, ") {
		t.Errorf("text %q", text)
	}
}

// Large threads do not hide the issue: it comes without comments.
func TestViewIssueCommentsTooLarge(t *testing.T) {
	e := newIssueEnv(t, mode{})
	id := e.fake.Issues("ws-1")[0].ID
	e.fake.AddComment("ws-1", multicatest.Comment{ID: "root", IssueID: id, AuthorType: "member", AuthorID: e.user, Content: "Uno"})
	for range 3000 { // the short form of each one is about 400 bytes
		e.fake.AddComment("ws-1", multicatest.Comment{IssueID: id, ParentID: "root", AuthorType: "member", AuthorID: e.user, Content: strings.Repeat("c", 400)})
	}
	text, isErr, st := e.tool(t, "ver_issue", map[string]any{"issue": "MW-1"})
	if isErr || st["titulo"] != "Login" || st["comentarios_no_leidos"] != true || len(st["comentarios"].([]any)) != 0 {
		t.Fatalf("error %v, out %v: %s", isErr, st, text)
	}
	contains(t, text, "- Título: Login", "\n- No pude leer los comentarios: los hilos son muy largos. Miralos en Multica.")
	if strings.Contains(text, "Sin comentarios") {
		t.Errorf("text %q", text)
	}
}

// The short form of Multica is a cut comment.
func TestViewIssueShortComment(t *testing.T) {
	e := newIssueEnv(t, mode{})
	e.fake.AddComment("ws-1", multicatest.Comment{IssueID: e.fake.Issues("ws-1")[0].ID, AuthorType: "member", AuthorID: e.user, Content: strings.Repeat("c", 1<<20)})
	_, isErr, st := e.tool(t, "ver_issue", map[string]any{"issue": "MW-1"})
	c := st["comentarios"].([]any)[0].(map[string]any)
	if n := len([]rune(c["contenido"].(string))); isErr || n != 201 || c["cortado"] != true {
		t.Errorf("%d characters, cut %v", n, c["cortado"])
	}
}

func TestViewIssueWithoutComments(t *testing.T) {
	e := newIssueEnv(t, mode{})
	text, _, _ := e.tool(t, "ver_issue", map[string]any{"issue": "MW-1"})
	contains(t, text, "\n- Sin comentarios.")
}

// The words for the system author do not change a name.
func TestViewIssueNameWithArticle(t *testing.T) {
	e := newIssueEnv(t, mode{})
	e.fake.AddMember("ws-1", "user-x", "Bot de el Equipo")
	is := e.fake.AddIssue("ws-1", multicatest.Issue{Title: "X"})
	e.fake.AddComment("ws-1", multicatest.Comment{IssueID: is.ID, AuthorType: "member", AuthorID: "user-x", Content: "Hola"})
	text, _, _ := e.tool(t, "ver_issue", map[string]any{"issue": "MW-3"})
	contains(t, text, "- Comentario de Bot de el Equipo (persona), ")
}

func TestListsHaveTheCreator(t *testing.T) {
	for _, tc := range []struct {
		name, tool string
		args       map[string]any
	}{
		{"listar_issues", "listar_issues", map[string]any{}},
		{"listar_issues/fecha", "listar_issues", map[string]any{"desde": "2026-11-01T00:00:00Z"}},
		{"buscar_issues", "buscar_issues", map[string]any{"texto": "informe"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			e := authorEnv(t)
			e.fake.AddIssue("ws-1", multicatest.Issue{Title: "Otro informe", CreatorType: "agent", CreatorID: "agent-2", CreatedAt: at(9, 10)})
			text, isErr, st := e.tool(t, tc.tool, tc.args)
			if isErr {
				t.Fatal(text)
			}
			got := map[any]map[string]any{}
			for i := range list(st, "issues") {
				is := issueAt(t, st, i)
				got[is["identificador"]] = is
			}
			jose, agent := got["MW-3"], got["MW-4"]
			if jose["creador"] != "José Gómez" || jose["tipo_creador"] != "persona" || jose["creado"] != "2026-12-02T10:00:00Z" ||
				jose["actualizado"] != "2026-12-08T12:00:00Z" {
				t.Errorf("MW-3: %v", jose)
			}
			if agent["creador"] != "Revisor" || agent["tipo_creador"] != "agente" {
				t.Errorf("MW-4: %v", agent)
			}
			contains(t, text, "- MW-3: Informe (pendiente)", ", creado por José Gómez (persona)", ", creado por Revisor (agente)")
			voiceReady(t, text)
		})
	}
}

// Each name list is read once per call, also when it fails.
func TestCreatorReadsOnce(t *testing.T) {
	e := authorEnv(t)
	for i := range 10 {
		e.fake.AddIssue("ws-1", multicatest.Issue{Title: fmt.Sprintf("Informe %d", i), CreatorType: "member", CreatorID: "user-jose"})
	}
	const members = "GET /api/workspaces/{wsid}/members"
	e.tool(t, "buscar_issues", map[string]any{"texto": "informe"})
	if n := e.fake.Calls(members); n != 1 {
		t.Errorf("%d reads of the members", n)
	}
	e.fake.FailRead(members, 500, `{"error":"x"}`)
	text, isErr, st := e.tool(t, "buscar_issues", map[string]any{"texto": "informe"})
	if isErr || issueAt(t, st, 0)["creador"] != "una persona" ||
		!strings.Contains(text, ", creado por una persona, ") {
		t.Errorf("without the members: %v %q", isErr, text)
	}
}

// Multica sends the emails of the members: no tool gives them.
func TestIssueToolsHaveNoEmail(t *testing.T) {
	e := authorEnv(t)
	for _, tc := range []struct {
		tool string
		args map[string]any
	}{
		{"ver_issue", map[string]any{"issue": "MW-3", "cantidad_comentarios": 50}},
		{"listar_issues", map[string]any{"estado": "todos"}},
		{"listar_issues", map[string]any{"desde": time.Unix(0, 0).UTC().Format(time.RFC3339)}},
		{"buscar_issues", map[string]any{"texto": "informe"}},
		{"buscar_issues", map[string]any{"texto": "informe", "desde": "2026-11-01T00:00:00Z"}},
	} {
		text, isErr, st := e.tool(t, tc.tool, tc.args)
		b, _ := json.Marshal(st)
		if isErr || !strings.Contains(string(b), "José Gómez") {
			t.Fatalf("%s: no people in the output, the test checks nothing: %s", tc.tool, b)
		}
		for _, bad := range []string{"@", "email", "avatar", multicatest.MemberEmail("user-jose")} {
			if strings.Contains(text, bad) || strings.Contains(string(b), bad) {
				t.Errorf("%s has %q: %s\n%s", tc.tool, bad, text, b)
			}
		}
	}
}
