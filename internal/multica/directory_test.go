package multica_test

import (
	"context"
	"encoding/json"
	"fmt"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/Mikroways/multica-mcp/internal/multica"
)

// A name with the form of an email keeps only the part before the "@".
func TestPersonName(t *testing.T) {
	for in, want := range map[string]string{
		"ana.perez@example.com":               "ana.perez",
		"  ana.perez@example.com ":            "  ana.perez ",
		"ANA+x@Mail.Example.COM":              "ANA+x",
		"ana@localhost":                       "ana",
		"ana＠example.com":                     "ana",
		"ana﹫example.com":                     "ana",
		"Ana Pérez <ana.perez@example.com>":   "Ana Pérez <ana.perez>",
		"Ana (ana@example.com, a@example.es)": "Ana (ana, a)",
		"ana@example.com@example.org":         "ana",
		// Not an email: no change.
		"Ana Pérez":     "Ana Pérez",
		"ana.perez":     "ana.perez",
		"@ana":          "@ana",
		"Ana @ Acme":    "Ana @ Acme",
		"":              "",
		"José O'Connor": "José O'Connor",
	} {
		b, _ := json.Marshal(in)
		var got multica.PersonName
		if err := json.Unmarshal(b, &got); err != nil || string(got) != want {
			t.Errorf("%q: got %q (%v), want %q", in, got, err, want)
		}
	}
	var n multica.PersonName = "x"
	if err := json.Unmarshal([]byte("null"), &n); err != nil || n != "" {
		t.Errorf("null: %q %v", n, err)
	}
}

// Every name of a person of the client goes through PersonName.
func TestPeopleHaveNoEmail(t *testing.T) {
	const name = `"name":"ana.perez@example.com","email":"ana.perez@example.com","avatar_url":"https://avatars.example.com/ana"`
	_, c := wireServer(t, map[string]route{
		"GET /api/workspaces/ws-1/members": {200, `[{"id":"m-1","user_id":"u-1","role":"guest","created_at":"2026-11-02T10:00:00-03:00",` + name + `}]`},
		"GET /api/me":                      {200, `{"id":"u-1",` + name + `}`},
		"GET /api/agents/a-1/tasks": {200, `[{"id":"t-1","agent_id":"a-1","attribution":{"source":"direct_human",
			"initiator":{"id":"u-1",` + name + `},"originator":{"id":"u-1",` + name + `}}}]`},
	})
	ctx := context.Background()
	members, err := c.Members(ctx, "mul_x", "ws-1")
	want := []multica.Member{{UserID: "u-1", Name: "ana.perez", Role: "guest",
		CreatedAt: multica.Time{Time: time.Date(2026, 11, 2, 13, 0, 0, 0, time.UTC)}}}
	if err != nil || !reflect.DeepEqual(members, want) {
		t.Fatalf("members: %+v %v", members, err)
	}
	if s := fmt.Sprintf("%#v", members); strings.Contains(s, "@") || strings.Contains(s, "avatars") {
		t.Errorf("the client kept the email or the avatar: %s", s)
	}
	// Me keeps the email: the link of the account compares it.
	me, err := c.Me(ctx, "mul_x")
	if err != nil || me != (multica.User{ID: "u-1", Name: "ana.perez", Email: "ana.perez@example.com"}) {
		t.Fatalf("me: %+v %v", me, err)
	}
	page, err := c.AgentTasks(ctx, "mul_x", "ws-1", "a-1", 1, "", true)
	if err != nil || len(page.Runs) != 1 {
		t.Fatalf("runs: %+v %v", page, err)
	}
	if a := page.Runs[0].Attribution; a.Initiator.Name != "ana.perez" || a.Originator.Name != "ana.perez" {
		t.Errorf("attribution: %+v %+v", a.Initiator, a.Originator)
	}
}

// Multica hides the guests from a client that does not declare that it knows
// the role: the total would be wrong.
func TestMembersAskForGuests(t *testing.T) {
	w, c := wireServer(t, map[string]route{"GET /api/workspaces/ws-1/members": {200, `[]`}, "GET /api/me": {200, `{}`}})
	if _, err := c.Members(context.Background(), "mul_x", "ws-1"); err != nil {
		t.Fatal(err)
	}
	if _, _, h, _ := w.last(); h.Get("X-Client-Capabilities") != "workspace-guests-v1" {
		t.Errorf("capabilities %q", h.Get("X-Client-Capabilities"))
	}
	if _, err := c.Me(context.Background(), "mul_x"); err != nil {
		t.Fatal(err)
	}
	if _, _, h, _ := w.last(); h.Get("X-Client-Capabilities") != "" {
		t.Errorf("another request has the capability")
	}
}

func TestProjectPage(t *testing.T) {
	w, c := wireServer(t, map[string]route{"GET /api/projects": {200,
		`{"projects":[{"id":"p-1","title":"Multica MCP","status":"in_progress","description":"SECRET"}],"total":21,"has_more":false}`}})
	page, err := c.ProjectPage(context.Background(), "mul_x", "ws-1", 20, 20)
	if err != nil || page.Total != 21 || !reflect.DeepEqual(page.Projects, []multica.Project{{ID: "p-1", Title: "Multica MCP", Status: "in_progress"}}) {
		t.Fatalf("page: %+v %v", page, err)
	}
	if _, q, h, _ := w.last(); !strings.Contains(q, "limit=20") || !strings.Contains(q, "offset=20") || h.Get("X-Workspace-ID") != "ws-1" {
		t.Errorf("query %q", q)
	}
}

func TestProjectStatusCounts(t *testing.T) {
	cell := func(status string, n int) string {
		return fmt.Sprintf(`{"key":"compound:x:status:%s","value":{"kind":"status","actor":null,"status":%q},"count":%d}`, status, status, n)
	}
	w, c := wireServer(t, map[string]route{"POST /api/issues/table/groups": {200, `{"query_fingerprint":"f","total":4,"groups":[
		{"key":"project:p-1","value":{"kind":"project","actor":null,"project_id":"p-1"},"count":4,
		 "secondary_groups":[` + cell("todo", 3) + `,` + cell("blocked", 0) + `,` + cell("qa", 1) + `]}],"next_cursor":null}`}})
	got, err := c.ProjectStatusCounts(context.Background(), "mul_x", "ws-1", []string{"p-1", "p-2"})
	want := map[string][]multica.FacetCount{"p-1": {{Key: "todo", Count: 3}, {Key: "qa", Count: 1}}}
	if err != nil || !reflect.DeepEqual(got, want) {
		t.Fatalf("counts: %+v %v", got, err)
	}
	_, _, _, sent := w.last()
	if g := fmt.Sprint(sent["group"]); g != "map[kind:compound primary:project secondary:status]" {
		t.Errorf("group %s", g)
	}
	if f := fmt.Sprint(sent["query"].(map[string]any)["filters"]); f != "map[project_ids:[p-1 p-2]]" {
		t.Errorf("filters %s", f)
	}
	if p := fmt.Sprint(sent["page"]); p != "map[limit:2]" {
		t.Errorf("page %s", p)
	}

	// Without projects there is nothing to ask: no filter would count all.
	got, err = c.ProjectStatusCounts(context.Background(), "mul_x", "ws-1", nil)
	if err != nil || len(got) != 0 {
		t.Fatalf("no projects: %+v %v", got, err)
	}
}

// The name in a mention of a person follows PersonName. The rest of the text
// does not change.
func TestMentionNames(t *testing.T) {
	const id = "0190a1b2-0000-7000-8000-000000000001"
	link := func(label string) string { return "[" + label + "](mention://member/" + id + ")" }
	old := func(label string) string { return `[@ id="` + id + `" label="` + label + `"]` }
	for _, tc := range []struct {
		name, in, want string
		cut            bool
	}{
		{name: "link", in: "Hola " + link("@ana.perez@correo.example") + ", mirá", want: "Hola " + link("@ana.perez") + ", mirá"},
		{name: "link without @", in: link("ana@correo.example"), want: link("ana")},
		{name: "two links", in: link("@ana@uno.example") + " " + link("@eva@dos.example"), want: link("@ana") + " " + link("@eva")},
		{name: "escaped brackets", in: link(`@Ana \(ana@correo.example\) \[TF\]`), want: link(`@Ana \(ana\) \[TF\]`)},
		{name: "plain brackets", in: link(`@Ana[TF] ana@correo.example`), want: link(`@Ana\[TF\] ana`)},
		{name: "old", in: "Hola " + old("ana.perez@correo.example") + ", mirá", want: "Hola " + old("ana.perez") + ", mirá"},
		{name: "old, other order", in: `[@ label="ana@correo.example" id="` + id + `"]`, want: `[@ label="ana" id="` + id + `"]`},
		// Not the name of a person in a mention: no change.
		{name: "name", in: link("@Ana Pérez") + old("Ana"), want: link("@Ana Pérez") + old("Ana")},
		{name: "written email", in: "a@b.example " + link("@Ana") + " c@d.example", want: "a@b.example " + link("@Ana") + " c@d.example"},
		{name: "written after a bracket", in: "[ver a@b.example " + link("@ana@c.example"), want: "[ver a@b.example " + link("@ana")},
		{name: "written in brackets", in: "[@Eva] a@b.example " + link("@ana@c.example"), want: "[@Eva] a@b.example " + link("@ana")},
		{name: "agent", in: "[@bot@x.example](mention://agent/" + id + ")", want: "[@bot@x.example](mention://agent/" + id + ")"},
		{name: "other link", in: "[a@b.example](mailto:a@b.example)", want: "[a@b.example](mailto:a@b.example)"},
		{name: "old without id", in: `[@ label="a@b.example"]`, want: `[@ label="a@b.example"]`},
		{name: "open, not cut", in: "[@ana@correo.example", want: "[@ana@correo.example"},
		// The short form of Multica can end inside a mention.
		{name: "cut in the name", in: "Hola [@ana.perez@corr…", want: "Hola [@ana.perez…", cut: true},
		{name: "cut after the name", in: "[@ana@correo.example]…", want: "[@ana]…", cut: true},
		{name: "cut in the link", in: "[@ana@correo.example](mention://mem…", want: "[@ana](mention://mem…", cut: true},
		{name: "cut in the old name", in: `[@ id="` + id + `" label="ana@corr…`, want: `[@ id="` + id + `" label="ana…`, cut: true},
		{name: "cut after a backslash", in: `Hola [@Ana \(ana@correo.example\…`, want: `Hola [@Ana \(ana…`, cut: true},
		{name: "cut after a mention", in: link("@ana@c.example") + " a@b.example…", want: link("@ana") + " a@b.example…", cut: true},
		{name: "cut written email", in: "[@Eva] a@b.example…", want: "[@Eva] a@b.example…", cut: true},
	} {
		if got := multica.MentionNames(tc.in, tc.cut); got != tc.want {
			t.Errorf("%s:\n got %s\nwant %s", tc.name, got, tc.want)
		}
	}
}
