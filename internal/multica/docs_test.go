package multica_test

import (
	"context"
	"errors"
	"net/url"
	"reflect"
	"strings"
	"testing"

	"github.com/Mikroways/multica-mcp/internal/multica"
)

const docID = "0190a1b2-0000-7000-8000-0000000000d1"

// secretDoc are the fields of a doc that no tool shows.
const secretDoc = `"workspace_id":"SECRET-WS","folder_id":"SECRET-FOLDER","position":1.5,"version_count":7,"owner_id":"SECRET-OWNER",
"created_by_type":"member","created_by_id":"SECRET-CREATOR","updated_by_type":"agent","updated_by_id":"SECRET-EDITOR","created_at":"2026-12-01T10:00:00Z"`

func TestSearchDocs(t *testing.T) {
	w, c := wireServer(t, map[string]route{"GET /api/docs/search": {200, `{"docs":[
{"id":"d-1","title":"VPN","revision":3,"visibility":"workspace","updated_at":"2026-12-28T22:00:00-03:00","match_source":"content","matched_snippet":"...la VPN de [@ana@correo.example...",` + secretDoc + `},
{"id":"d-2","title":"Mis notas","revision":1,"visibility":"private","updated_at":"2026-12-28T10:00:00Z","match_source":"title",` + secretDoc + `}]}`}})
	got, err := c.SearchDocs(context.Background(), "mul_x", "ws-1", multica.DocSearch{Query: "la vpn & más", Limit: 21, Offset: 20})
	want := []multica.FoundDoc{
		{ID: "d-1", Title: "VPN", Visibility: "workspace", UpdatedAt: at("2026-12-29T01:00:00Z"), Snippet: "...la VPN de [@ana@correo.example..."},
		{ID: "d-2", Title: "Mis notas", Visibility: "private", UpdatedAt: at("2026-12-28T10:00:00Z")}}
	if err != nil || !reflect.DeepEqual(got, want) {
		t.Fatalf("docs %v\n got %+v\nwant %+v", err, got, want)
	}
	keepsNoSecret(t, got)
	if got[0].Private() || !got[1].Private() {
		t.Errorf("private: %v %v", got[0].Private(), got[1].Private())
	}
	_, uri, h, _ := w.last()
	u, _ := url.Parse(uri)
	if q := u.Query(); q.Get("q") != "la vpn & más" || q.Get("limit") != "21" || q.Get("offset") != "20" || h.Get("X-Workspace-ID") != "ws-1" {
		t.Errorf("request %q", uri)
	}
}

// The scope always goes in the request: the default of Multica for a person
// also searches the private docs.
func TestSearchDocsAlwaysSendsTheScope(t *testing.T) {
	w, c := wireServer(t, map[string]route{"GET /api/docs/search": {200, `{"docs":[]}`}})
	for private, want := range map[bool]string{false: "workspace", true: "all"} {
		if _, err := c.SearchDocs(context.Background(), "mul_x", "ws-1", multica.DocSearch{Query: "x", Private: private, Limit: 1}); err != nil {
			t.Fatal(err)
		}
		_, uri, _, _ := w.last()
		if u, _ := url.Parse(uri); !reflect.DeepEqual(u.Query()["scope"], []string{want}) {
			t.Errorf("private %v: request %q", private, uri)
		}
	}
}

func TestGetDoc(t *testing.T) {
	w, c := wireServer(t, map[string]route{"GET /api/docs/" + docID: {200,
		`{"id":"` + docID + `","title":"VPN","revision":3,"visibility":"private","updated_at":"2026-12-28T10:00:00Z","content":"# Uno\n\ndos",` + secretDoc + `}`}})
	got, err := c.GetDoc(context.Background(), "mul_x", "ws-1", docID)
	want := multica.Doc{ID: docID, Title: "VPN", Revision: 3, Visibility: "private", UpdatedAt: at("2026-12-28T10:00:00Z"), Content: "# Uno\n\ndos"}
	if err != nil || !reflect.DeepEqual(got, want) {
		t.Fatalf("doc %v\n got %+v\nwant %+v", err, got, want)
	}
	keepsNoSecret(t, got)
	// flush=true makes Multica save the edition in progress: a read must not.
	if _, uri, h, _ := w.last(); uri != "/api/docs/"+docID || h.Get("X-Workspace-ID") != "ws-1" {
		t.Errorf("request %q", uri)
	}
}

// Only "workspace" is not private: an unknown visibility is not shown as shared.
func TestDocPrivate(t *testing.T) {
	for v, want := range map[string]bool{"workspace": false, "private": true, "": true, "other": true} {
		if got := (multica.Doc{Visibility: v}).Private(); got != want {
			t.Errorf("%q: private %v", v, got)
		}
	}
}

func TestDocErrorsHaveTheFixedRoute(t *testing.T) {
	_, c := wireServer(t, map[string]route{"GET /api/docs/search": {400, `{"error":"texto-buscado"}`},
		"GET /api/docs/" + docID: {200, `{"content":"` + strings.Repeat("a", 1<<20) + `"}`}})
	ctx := context.Background()
	_, err := c.SearchDocs(ctx, "mul_x", "ws-1", multica.DocSearch{Query: "texto-buscado", Limit: 1})
	if multica.StatusOf(err) != 400 || err.Error() != "multica: GET /api/docs/search: 400" {
		t.Errorf("search: %v", err)
	}
	_, err = c.GetDoc(ctx, "mul_x", "ws-1", docID)
	if !errors.Is(err, multica.ErrTooLarge) || err.Error() != "multica: GET /api/docs/{id}: response too large" {
		t.Errorf("large doc: %v", err)
	}
	_, err = c.GetDoc(ctx, "mul_x", "ws-1", "otro-id")
	if multica.StatusOf(err) != 404 || strings.Contains(err.Error(), "otro-id") {
		t.Errorf("other doc: %v", err)
	}
}

// Multica cuts the snippet at the two ends. No email of the snippet goes out,
// written or in a mention, and the name in a mention stays.
func TestSnippetNames(t *testing.T) {
	const id = "0190a1b2-0000-7000-8000-000000000001"
	for _, tc := range []struct{ name, in, want string }{
		{"whole mention", "Hola [@ana.perez@correo.example](mention://member/" + id + "), mirá", "Hola [@ana.perez](mention://member/" + id + "), mirá"},
		{"mention with a name", "Hola [@Ana Pérez](mention://member/" + id + ")", "Hola [@Ana Pérez](mention://member/" + id + ")"},
		{"escaped mention", `[@Ana \(ana@correo.example\) \[TF\]](mention://member/x)`, `[@Ana \(ana\) \[TF\]](mention://member/x)`},
		{"written", "Escribí a ana@correo.example, o a <eva@correo.example>.", "Escribí a ana, o a <eva>."},
		{"other mark", "ana＠correo.example ana﹫correo.example", "ana ana"},
		{"cut at the end, in the domain", "Hola [@ana.perez@corr...", "Hola [@ana.perez..."},
		{"cut at the end, after the mark", "Hola [@ana.perez@...", "Hola [@ana.perez@..."},
		{"cut at the end, in the link", "Hola [@ana@correo.example](mention://mem...", "Hola [@ana](mention://mem..."},
		{"cut at the end, old", `[@ id="` + id + `" label="ana@corr...`, `[@ id="` + id + `" label="ana...`},
		{"cut at the start, before the name", "...@ana.perez@correo.example](mention://member/" + id + ") VPN", "...@ana.perez](mention://member/" + id + ") VPN"},
		{"cut at the start, in the name", "...rez@correo.example](mention://member/" + id + ") VPN", "...rez](mention://member/" + id + ") VPN"},
		{"cut at the start, only the domain", "...@correo.example](mention://member/" + id + ") VPN", "...](mention://member/" + id + ") VPN"},
		{"cut at the start, old", `...a@correo.example"] VPN`, `...a"] VPN`},
		{"cut at the two ends", "...rez@correo.example](mention://member/" + id + ") VPN [@eva@corr...", "...rez](mention://member/" + id + ") VPN [@eva..."},
		{"no mark of the cut", "@correo.example](mention://member/" + id + ")", "](mention://member/" + id + ")"},
		{"no email", "...VPN de la @Ana, 5 @ 3...", "...VPN de la @Ana, 5 @ 3..."},
		{"empty", "", ""},
	} {
		if got := multica.SnippetNames(tc.in); got != tc.want {
			t.Errorf("%s:\n got %s\nwant %s", tc.name, got, tc.want)
		}
	}
}
