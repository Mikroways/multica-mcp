package multica_test

import (
	"context"
	"encoding/json"
	"net/http"
	"reflect"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Mikroways/multica-mcp/internal/multica"
)

// rowJSON is one row of POST /api/issues/table/rows of Multica v0.14.3, with
// fields that the client must not keep.
const rowJSON = `{"issue":{"id":"i-1","workspace_id":"ws-1","identifier":"MW-7","title":"Arreglar login",
"description":"Detalle","status":"in_progress","status_name":"En curso","priority":"high",
"assignee_type":"agent","assignee_id":"a-1","creator_type":"member","creator_id":"u-9","project_id":"p-1",
"created_at":"2026-12-01T08:30:00-03:00","updated_at":"2026-12-09T10:00:00Z","metadata":{"secret":"x"}},
"direct_child_count":0}`

func jsonEqual(t *testing.T, got map[string]any, want string) {
	t.Helper()
	var w map[string]any
	if err := json.Unmarshal([]byte(want), &w); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(got, w) {
		g, _ := json.Marshal(got)
		t.Errorf("body\n got %s\nwant %s", g, want)
	}
}

func TestIssueTableRows(t *testing.T) {
	w, c := wireServer(t, map[string]route{
		"POST /api/issues/table/rows": {200, `{"query_fingerprint":"fp","group_key":null,"parent_id":null,"total":41,
"rows":[` + rowJSON + `],"branch_total":1,"next_cursor":"bXVsdGljYQ"}`},
	})
	start := time.Date(2026, 12, 7, 0, 0, 0, 0, time.FixedZone("ART", -3*3600))
	end := time.Date(2026, 12, 14, 0, 0, 0, 0, time.UTC)
	got, err := c.IssueTableRows(context.Background(), "mul_x", "ws-1", multica.TableQuery{
		Statuses: []string{"todo", "in_progress"}, AssigneeType: "agent", AssigneeID: "a-1", ProjectID: "p-1",
		DateField: "updated_at", Start: start, End: end,
	}, 20, "")
	if err != nil {
		t.Fatal(err)
	}
	want := multica.Issue{
		ID: "i-1", Identifier: "MW-7", Title: "Arreglar login", Description: "Detalle",
		Status: "in_progress", StatusName: "En curso", Priority: "high",
		AssigneeType: "agent", AssigneeID: "a-1", ProjectID: "p-1", CreatorType: "member", CreatorID: "u-9",
		CreatedAt: multica.Time{Time: time.Date(2026, 12, 1, 11, 30, 0, 0, time.UTC)},
		UpdatedAt: multica.Time{Time: time.Date(2026, 12, 9, 10, 0, 0, 0, time.UTC)},
	}
	if got.Total != 41 || got.NextCursor != "bXVsdGljYQ" || len(got.Issues) != 1 {
		t.Fatalf("page %+v", got)
	}
	is := got.Issues[0]
	if !is.CreatedAt.Equal(want.CreatedAt.Time) || !is.UpdatedAt.Equal(want.UpdatedAt.Time) {
		t.Fatalf("times %v %v", is.CreatedAt, is.UpdatedAt)
	}
	is.CreatedAt, is.UpdatedAt = want.CreatedAt, want.UpdatedAt
	if !reflect.DeepEqual(is, want) {
		t.Fatalf("issue\n got %+v\nwant %+v", is, want)
	}
	method, uri, h, body := w.last()
	if method != "POST" || uri != "/api/issues/table/rows" || h.Get("X-Workspace-ID") != "ws-1" {
		t.Fatalf("request %s %s %v", method, uri, h)
	}
	jsonEqual(t, body, `{"query":{"scope":{"kind":"workspace"},
"filters":{"statuses":["todo","in_progress"],"assignees":[{"type":"agent","id":"a-1"}],"project_ids":["p-1"],
"date":{"field":"updated_at","start":"2026-12-07T03:00:00Z","end":"2026-12-14T00:00:00Z"}},
"sort":{"field":"updated_at","direction":"desc"}},
"group":{"kind":"none"},"hierarchy":{"enabled":false},"page":{"limit":20}}`)

	// Without filters, and with a cursor.
	_, err = c.IssueTableRows(context.Background(), "mul_x", "ws-1", multica.TableQuery{}, 20, "bXVsdGljYQ")
	if err != nil {
		t.Fatal(err)
	}
	_, _, _, body = w.last()
	jsonEqual(t, body, `{"query":{"scope":{"kind":"workspace"},"filters":{},"sort":{"field":"updated_at","direction":"desc"}},
"group":{"kind":"none"},"hierarchy":{"enabled":false},"page":{"limit":20,"cursor":"bXVsdGljYQ"}}`)
}

// The table is a query: a 5xx tries again, like a GET.
func TestIssueTableQueriesAreReads(t *testing.T) {
	var calls atomic.Int32
	srv := newRawServer(t, func(w http.ResponseWriter, _ *http.Request) {
		calls.Add(1)
		w.WriteHeader(503)
	})
	c := multica.New(srv, nil, "test").WithRetryWait(time.Millisecond)
	if _, err := c.IssueTableRows(context.Background(), "mul_x", "ws-1", multica.TableQuery{}, 20, ""); multica.StatusOf(err) != 503 {
		t.Fatalf("rows: %v", err)
	}
	if _, err := c.IssueTableFacets(context.Background(), "mul_x", "ws-1", multica.TableQuery{}, "status"); multica.StatusOf(err) != 503 {
		t.Fatalf("facets: %v", err)
	}
	if n := calls.Load(); n != 6 {
		t.Fatalf("%d calls, want 6", n)
	}
}

func TestIssueTableFacets(t *testing.T) {
	w, c := wireServer(t, map[string]route{
		"POST /api/issues/table/facets": {200, `{"query_fingerprint":"fp","total":9,"facets":[
{"kind":"status","values":[{"key":"done","count":2},{"key":"todo","count":7}]},
{"kind":"assignee","values":[{"key":"__none__","count":1},{"key":"agent:a-1","count":8}]},
{"kind":"project","values":[{"key":"p-1","count":9}]}]}`},
	})
	start := time.Date(2026, 12, 7, 0, 0, 0, 0, time.UTC)
	got, err := c.IssueTableFacets(context.Background(), "mul_x", "ws-1", multica.TableQuery{
		DateField: "created_at", Start: start, End: start.Add(7 * 24 * time.Hour),
	}, "status", "assignee", "project")
	if err != nil {
		t.Fatal(err)
	}
	want := multica.Facets{Total: 9,
		Status:   []multica.FacetCount{{Key: "done", Count: 2}, {Key: "todo", Count: 7}},
		Assignee: []multica.FacetCount{{Key: "__none__", Count: 1}, {Key: "agent:a-1", Count: 8}},
		Project:  []multica.FacetCount{{Key: "p-1", Count: 9}},
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("facets\n got %+v\nwant %+v", got, want)
	}
	_, uri, _, body := w.last()
	if uri != "/api/issues/table/facets" {
		t.Fatalf("uri %s", uri)
	}
	jsonEqual(t, body, `{"query":{"scope":{"kind":"workspace"},
"filters":{"date":{"field":"created_at","start":"2026-12-07T00:00:00Z","end":"2026-12-14T00:00:00Z"}},
"sort":{"field":"updated_at","direction":"desc"}},
"facets":[{"kind":"status"},{"kind":"assignee"},{"kind":"project"}],"include_total":true}`)
}

func TestIssueStatuses(t *testing.T) {
	w, c := wireServer(t, map[string]route{
		"GET /api/issue-statuses": {200, `{"statuses":[
{"id":"s-1","key":"todo","name":"Todo","category":"unstarted","description":"x","archived_at":null},
{"id":"s-2","key":"qa","name":"QA","category":"started","archived_at":"2026-12-01T00:00:00Z"}],
"categories":["backlog"],"total":2}`},
	})
	got, err := c.IssueStatuses(context.Background(), "mul_x", "ws-1")
	want := []multica.IssueStatus{{Key: "todo", Name: "Todo", Category: "unstarted"}, {Key: "qa", Name: "QA", Category: "started"}}
	if err != nil || !reflect.DeepEqual(got, want) {
		t.Fatalf("got %+v, %v", got, err)
	}
	// Archived statuses too: issues can still have them.
	if _, uri, h, _ := w.last(); uri != "/api/issue-statuses?include_archived=true" || h.Get("X-Workspace-ID") != "ws-1" {
		t.Fatalf("uri %s", uri)
	}
}

// A bad time of Multica is the zero time, not an error of the whole list.
func TestTimeIsLenient(t *testing.T) {
	var v struct {
		A, B, C, D multica.Time
	}
	err := json.Unmarshal([]byte(`{"A":"2026-12-09T10:00:00.123+01:00","B":"","C":null,"D":"ayer"}`), &v)
	if err != nil || !v.A.Equal(time.Date(2026, 12, 9, 9, 0, 0, 123e6, time.UTC)) || !v.B.IsZero() || !v.C.IsZero() || !v.D.IsZero() {
		t.Fatalf("%v %+v", err, v)
	}
	if !strings.HasSuffix(v.A.UTC().Format(time.RFC3339), "Z") {
		t.Fatal("not UTC")
	}
}
