package multica_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Mikroways/multica-mcp/internal/multica"
)

// wire records the last request and answers with a fixed response per route.
type wire struct {
	mu     sync.Mutex
	method string
	uri    string
	header http.Header
	body   map[string]any
}

func (w *wire) last() (string, string, http.Header, map[string]any) {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.method, w.uri, w.header, w.body
}

func wireServer(t *testing.T, routes map[string]struct {
	status int
	body   string
}) (*wire, *multica.Client) {
	t.Helper()
	w := &wire{}
	url := newRawServer(t, func(rw http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		var m map[string]any
		_ = json.Unmarshal(b, &m)
		w.mu.Lock()
		w.method, w.uri, w.header, w.body = r.Method, r.URL.RequestURI(), r.Header.Clone(), m
		w.mu.Unlock()
		resp, ok := routes[r.Method+" "+r.URL.Path]
		if !ok {
			rw.WriteHeader(http.StatusNotFound)
			return
		}
		rw.Header().Set("Content-Type", "application/json")
		rw.WriteHeader(resp.status)
		_, _ = rw.Write([]byte(resp.body))
	})
	return w, multica.New(url, nil, "test")
}

type route = struct {
	status int
	body   string
}

const issueJSON = `{"id":"i-1","identifier":"MW-7","title":"Arreglar login","description":"Detalle",
"status":"in_progress","status_name":"En curso","status_category":"in_progress","priority":"high",
"assignee_type":"agent","assignee_id":"a-1","project_id":"p-1","creator_type":"member","creator_id":"u-1","created_at":"2026-12-01T08:30:00-03:00",
"updated_at":"2026-12-09T10:00:00Z"}`

var wantIssue = multica.Issue{
	ID: "i-1", Identifier: "MW-7", Title: "Arreglar login", Description: "Detalle",
	Status: "in_progress", StatusName: "En curso", Priority: "high",
	AssigneeType: "agent", AssigneeID: "a-1", ProjectID: "p-1",
	CreatorType: "member", CreatorID: "u-1",
	CreatedAt: multica.Time{Time: time.Date(2026, 12, 1, 11, 30, 0, 0, time.UTC)},
	UpdatedAt: multica.Time{Time: time.Date(2026, 12, 9, 10, 0, 0, 0, time.UTC)},
}

func TestListIssues(t *testing.T) {
	w, c := wireServer(t, map[string]route{
		"GET /api/issues": {200, `{"issues":[` + issueJSON + `],"total":12,"created_by_user_id":"u"}`},
	})
	got, err := c.ListIssues(context.Background(), "mul_x", "ws-1", multica.IssueFilter{
		Categories: []string{"unstarted", "started"}, AssigneeType: "member", AssigneeID: "u-1",
		ProjectID: "p-1", Limit: 5, Offset: 20,
	})
	if err != nil || got.Total != 12 || len(got.Issues) != 1 || !reflect.DeepEqual(got.Issues[0], wantIssue) {
		t.Fatalf("got %+v, %v", got, err)
	}
	_, uri, h, _ := w.last()
	for _, part := range []string{"status_categories=unstarted%2Cstarted", "assignee_types=member", "assignee_id=u-1",
		"project_id=p-1", "limit=5", "offset=20", "sort=updated_at", "direction=desc"} {
		if !strings.Contains(uri, part) {
			t.Errorf("query %q has no %q", uri, part)
		}
	}
	if h.Get("X-Workspace-ID") != "ws-1" || h.Get("Authorization") != "Bearer mul_x" {
		t.Errorf("headers: %v", h)
	}

	_, _ = c.ListIssues(context.Background(), "mul_x", "ws-1", multica.IssueFilter{Statuses: []string{"todo"}, Limit: 5})
	if _, uri, _, _ := w.last(); !strings.Contains(uri, "statuses=todo") || strings.Contains(uri, "status_categories") ||
		strings.Contains(uri, "offset") {
		t.Errorf("status filter: %s", uri)
	}
}

func TestSearchIssues(t *testing.T) {
	found := strings.Replace(issueJSON, `"id":"i-1"`, `"match_source":"comment","matched_snippet":"…vpn…","id":"i-1"`, 1)
	w, c := wireServer(t, map[string]route{
		"GET /api/issues/search": {200, `{"issues":[` + found + `]}`},
	})
	got, err := c.SearchIssues(context.Background(), "mul_x", "ws-1", multica.SearchFilter{
		Query: "vpn del cluster", ProjectID: "p-1", IncludeClosed: true, Limit: 21, Offset: 20,
	})
	want := []multica.FoundIssue{{Issue: wantIssue, MatchSource: "comment"}}
	if err != nil || !reflect.DeepEqual(got, want) {
		t.Fatalf("got %+v, %v", got, err)
	}
	_, uri, h, _ := w.last()
	for _, part := range []string{"q=vpn+del+cluster", "project_id=p-1", "include_closed=true", "limit=21", "offset=20"} {
		if !strings.Contains(uri, part) {
			t.Errorf("query %q has no %q", uri, part)
		}
	}
	if h.Get("X-Workspace-ID") != "ws-1" || h.Get("Authorization") != "Bearer mul_x" {
		t.Errorf("headers: %v", h)
	}

	// Default values are not sent: Multica leaves out the closed issues.
	got, err = c.SearchIssues(context.Background(), "mul_x", "ws-1", multica.SearchFilter{Query: "MW-7"})
	if err != nil || len(got) != 1 {
		t.Fatalf("got %+v, %v", got, err)
	}
	if _, uri, _, _ := w.last(); uri != "/api/issues/search?q=MW-7" {
		t.Errorf("uri %s", uri)
	}
}

// The search text goes in the query, never in the route of an error.
func TestSearchIssuesErrorHasNoText(t *testing.T) {
	_, c := wireServer(t, map[string]route{"GET /api/issues/search": {500, `{"error":"secreto-buscado"}`}})
	_, err := c.SearchIssues(context.Background(), "mul_x", "ws-1", multica.SearchFilter{Query: "secreto-buscado"})
	var ae *multica.APIError
	if !errors.As(err, &ae) || ae.Path != "/api/issues/search" || strings.Contains(err.Error(), "secreto-buscado") {
		t.Fatalf("err %v", err)
	}
}

func TestGetIssueEscapesTheRef(t *testing.T) {
	w, c := wireServer(t, map[string]route{"GET /api/issues/MW-7": {200, issueJSON}})
	got, err := c.GetIssue(context.Background(), "mul_x", "ws-1", "MW-7")
	if err != nil || !reflect.DeepEqual(got, wantIssue) {
		t.Fatalf("got %+v, %v", got, err)
	}
	if _, uri, _, _ := w.last(); uri != "/api/issues/MW-7" {
		t.Errorf("uri %s", uri)
	}
}

// Multica gives whole threads, by the activity of the thread: the client puts
// the comments in order of time, takes the last n and leaves out the
// tombstones of deleted comments.
func TestLatestComments(t *testing.T) {
	w, c := wireServer(t, map[string]route{"GET /api/issues/i-1/comments": {200, `[
		{"id":"c-3","author_type":"agent","author_id":"a-1","content":"Tres","created_at":"2026-12-09T12:00:00Z"},
		{"id":"c-1","author_type":"member","author_id":"u-1","content":"Uno","created_at":"2026-12-09T10:00:00Z","author_email":"u@example.com"},
		{"id":"c-2","author_type":"member","author_id":"u-1","content":"","created_at":"2026-12-09T11:00:00Z","deleted_at":"2026-12-09T11:30:00Z"},
		{"id":"c-4","author_type":"system","author_id":"","content":"Cuatro","parent_id":"c-1","created_at":"2026-12-09T13:00:00Z"}]`}})
	day := func(h int) multica.Time { return multica.Time{Time: time.Date(2026, 12, 9, h, 0, 0, 0, time.UTC)} }
	got, more, err := c.LatestComments(context.Background(), "mul_x", "ws-1", "i-1", 2, time.Time{})
	want := []multica.Comment{
		{ID: "c-3", AuthorType: "agent", AuthorID: "a-1", Content: "Tres", CreatedAt: day(12)},
		{ID: "c-4", AuthorType: "system", Content: "Cuatro", CreatedAt: day(13)},
	}
	if err != nil || !more || !reflect.DeepEqual(got, want) {
		t.Fatalf("got %+v, %v, %v", got, more, err)
	}
	// One thread more than n tells if there are older comments.
	if _, uri, _, _ := w.last(); uri != "/api/issues/i-1/comments?recent=3" {
		t.Errorf("uri %s", uri)
	}

	got, more, err = c.LatestComments(context.Background(), "mul_x", "ws-1", "i-1", 3, day(10).Time)
	if err != nil || more || len(got) != 3 || got[0].ID != "c-1" {
		t.Fatalf("got %+v, %v, %v", got, more, err)
	}
	// since of Multica is exclusive: from is inclusive.
	if _, uri, _, _ := w.last(); uri != "/api/issues/i-1/comments?recent=4&since=2026-12-09T09%3A59%3A59.999999Z" {
		t.Errorf("uri %s", uri)
	}
}

// commentServer answers with rows, whole or short, and records the queries.
// A response can be too large for the client (1 MiB).
func commentServer(t *testing.T, whole, short func(since string) string) (*multica.Client, *[]string) {
	t.Helper()
	queries := &[]string{}
	url := newRawServer(t, func(rw http.ResponseWriter, r *http.Request) {
		*queries = append(*queries, r.URL.RawQuery)
		f := whole
		if r.URL.Query().Get("summary") == "true" {
			f = short
		}
		_, _ = io.WriteString(rw, f(r.URL.Query().Get("since")))
	})
	return multica.New(url, nil, "test"), queries
}

func commentRow(id, content, at string, cut bool) string {
	return fmt.Sprintf(`{"id":%q,"author_type":"member","author_id":"u-1","content":%q,"content_truncated":%v,"created_at":%q}`, id, content, cut, at)
}

// The size of a thread does not cut its last comments: when all the threads
// do not fit in a response, the client finds the last comments in the short
// form and reads them again from the date of the first one.
func TestLatestCommentsInALargeThread(t *testing.T) {
	huge, fits := strings.Repeat("x", 1<<20), strings.Repeat("y", 500)
	const t1, t2 = "2026-12-09T10:00:00Z", "2026-12-09T11:00:00Z"
	c, queries := commentServer(t, func(since string) string {
		if since == "" {
			return `[` + commentRow("c-1", huge, t1, false) + `,` + commentRow("c-2", fits, t2, false) + `]`
		}
		return `[` + commentRow("c-2", fits, t2, false) + `,` + commentRow("c-3", "llegó ahora", t2, false) + `]`
	}, func(string) string {
		return `[` + commentRow("c-1", "corto…", t1, true) + `,` + commentRow("c-2", "corto…", t2, true) + `]`
	})
	got, more, err := c.LatestComments(context.Background(), "mul_x", "ws-1", "i-1", 1, time.Time{})
	if err != nil || !more || len(got) != 1 || got[0].ID != "c-2" || got[0].Content != fits || got[0].Truncated {
		t.Fatalf("got %+v, %v, %v", got, more, err)
	}
	want := []string{"recent=2", "recent=2&summary=true", "recent=2&since=2026-12-09T10%3A59%3A59.999999Z"}
	if !reflect.DeepEqual(*queries, want) {
		t.Errorf("queries %q", *queries)
	}
}

// A comment that never fits stays in the short form of Multica.
func TestLatestCommentsShortForm(t *testing.T) {
	row := func(content string, cut bool) string {
		return `[` + commentRow("c-1", content, "2026-12-09T10:00:00Z", cut) + `]`
	}
	c, _ := commentServer(t, func(string) string { return row(strings.Repeat("x", 1<<20), false) },
		func(string) string { return row("corto…", true) })
	got, _, err := c.LatestComments(context.Background(), "mul_x", "ws-1", "i-1", 2, time.Time{})
	if err != nil || len(got) != 1 || got[0].Content != "corto…" || !got[0].Truncated {
		t.Fatalf("got %d comments, %v", len(got), err)
	}
}

// If the read of the whole comments fails, the short form is the answer.
func TestLatestCommentsWholeReadFails(t *testing.T) {
	url := newRawServer(t, func(rw http.ResponseWriter, r *http.Request) {
		switch {
		case r.URL.Query().Get("summary") == "true":
			_, _ = io.WriteString(rw, `[`+commentRow("c-1", "corto…", "2026-12-09T10:00:00Z", true)+`]`)
		case r.URL.Query().Get("since") == "":
			_, _ = io.WriteString(rw, `["`+strings.Repeat("x", 1<<20)+`"]`)
		default:
			rw.WriteHeader(http.StatusServiceUnavailable)
		}
	})
	got, _, err := multica.New(url, nil, "test").WithRetryWait(time.Millisecond).
		LatestComments(context.Background(), "mul_x", "ws-1", "i-1", 2, time.Time{})
	if err != nil || len(got) != 1 || !got[0].Truncated {
		t.Fatalf("got %+v, %v", got, err)
	}
}

func TestLatestCommentsTooLarge(t *testing.T) {
	huge := func(string) string { return `["` + strings.Repeat("x", 1<<20) + `"]` }
	c, _ := commentServer(t, huge, huge)
	if _, _, err := c.LatestComments(context.Background(), "mul_x", "ws-1", "i-1", 2, time.Time{}); !errors.Is(err, multica.ErrTooLarge) {
		t.Fatalf("err %v", err)
	}
}

// Multica gives the time in seconds: the ID orders the comments of a second.
func TestLatestCommentsInTheSameSecond(t *testing.T) {
	const at = "2026-12-09T10:00:00Z"
	rows := func(string) string {
		return `[` + commentRow("c-2", "Dos", at, false) + `,` + commentRow("c-1", "Uno", at, false) + `]`
	}
	c, _ := commentServer(t, rows, rows)
	got, _, err := c.LatestComments(context.Background(), "mul_x", "ws-1", "i-1", 1, time.Time{})
	if err != nil || len(got) != 1 || got[0].ID != "c-2" {
		t.Fatalf("got %+v, %v", got, err)
	}
}

func TestCreateIssue(t *testing.T) {
	w, c := wireServer(t, map[string]route{"POST /api/issues": {201, issueJSON}})
	got, err := c.CreateIssue(context.Background(), "mul_x", "ws-1", multica.NewIssue{
		Title: "Arreglar login", Description: "Detalle", Status: "todo", Priority: "high",
		AssigneeType: "agent", AssigneeID: "a-1", ProjectID: "p-1", AllowDuplicate: true,
	})
	if err != nil || got.ID != "i-1" {
		t.Fatalf("got %+v, %v", got, err)
	}
	_, _, _, body := w.last()
	want := map[string]any{"title": "Arreglar login", "description": "Detalle", "status": "todo", "priority": "high",
		"assignee_type": "agent", "assignee_id": "a-1", "project_id": "p-1", "allow_duplicate": true}
	if !reflect.DeepEqual(body, want) {
		t.Errorf("body %v", body)
	}
	// Empty optional fields are not sent.
	_, _ = c.CreateIssue(context.Background(), "mul_x", "ws-1", multica.NewIssue{Title: "Solo"})
	if _, _, _, body := w.last(); !reflect.DeepEqual(body, map[string]any{"title": "Solo"}) {
		t.Errorf("minimal body %v", body)
	}
}

func TestAPIErrorCode(t *testing.T) {
	_, c := wireServer(t, map[string]route{
		"POST /api/issues":    {409, `{"code":"active_duplicate_issue","error":"x","issue":{"id":"i-9"}}`},
		"PUT /api/issues/i-1": {413, `{"code":"Field Too Long! mul_secret","error":"x"}`},
	})
	_, err := c.CreateIssue(context.Background(), "mul_x", "ws-1", multica.NewIssue{Title: "t"})
	var ae *multica.APIError
	if !errors.As(err, &ae) || ae.Status != 409 || ae.Code != "active_duplicate_issue" {
		t.Fatalf("got %#v", err)
	}
	_, _, err = c.AssignIssue(context.Background(), "mul_x", "ws-1", "i-1", "agent", "a-1")
	if !errors.As(err, &ae) || ae.Status != 413 || ae.Code != "" {
		t.Fatalf("a code with another form must be dropped: %#v", err)
	}
	if strings.Contains(err.Error(), "mul_") {
		t.Fatalf("error has the body: %v", err)
	}
}

func TestAssignIssue(t *testing.T) {
	w, c := wireServer(t, map[string]route{"PUT /api/issues/i-1": {200, strings.TrimSuffix(issueJSON, "}") +
		`,"run_outcome":{"target_type":"agent","target_id":"a-1","status":"queued","reason_code":""}}`}})
	got, out, err := c.AssignIssue(context.Background(), "mul_x", "ws-1", "i-1", "agent", "a-1")
	if err != nil || got.ID != "i-1" || out == nil || *out != (multica.Outcome{TargetType: "agent", TargetID: "a-1", Status: "queued"}) {
		t.Fatalf("got %+v %+v, %v", got, out, err)
	}
	if _, _, _, body := w.last(); !reflect.DeepEqual(body, map[string]any{"assignee_type": "agent", "assignee_id": "a-1"}) {
		t.Errorf("body %v", body)
	}
}

func TestAddComment(t *testing.T) {
	w, c := wireServer(t, map[string]route{"POST /api/issues/i-1/comments": {201,
		`{"id":"c-2","issue_id":"i-1","author_type":"member","author_id":"u-1","content":"Hola",
"trigger_outcomes":[{"target_type":"agent","target_id":"a-2","status":"queued","reason_code":""}]}`}})
	got, outs, err := c.AddComment(context.Background(), "mul_x", "ws-1", "i-1", "Hola", "key-1")
	if err != nil || got.ID != "c-2" || len(outs) != 1 || outs[0].TargetID != "a-2" {
		t.Fatalf("got %+v %+v, %v", got, outs, err)
	}
	_, _, h, body := w.last()
	if h.Get("Idempotency-Key") != "key-1" || !reflect.DeepEqual(body, map[string]any{"content": "Hola"}) {
		t.Errorf("header %q, body %v", h.Get("Idempotency-Key"), body)
	}
}

func TestPreviews(t *testing.T) {
	w, c := wireServer(t, map[string]route{
		"POST /api/issues/preview-trigger": {200, `{"triggers":[{"issue_id":"i-1","agent_id":"a-1","source":"assign"}],"total_count":1}`},
		"POST /api/issues/i-1/comments/trigger-preview": {200,
			`{"agents":[{"id":"a-2","name":"Revisor","source":"mention_agent","reason":"x"}],"blocked":[{"target_type":"agent","target_id":"a-3","status":"blocked","reason_code":"invocation_not_allowed"}]}`},
	})
	ids, err := c.PreviewTrigger(context.Background(), "mul_x", "ws-1", multica.TriggerPreview{
		IssueIDs: []string{"i-1"}, AssigneeType: "agent", AssigneeID: "a-1"})
	if err != nil || !reflect.DeepEqual(ids, []string{"a-1"}) {
		t.Fatalf("preview-trigger: %v %v", ids, err)
	}
	_, _, _, body := w.last()
	if body["is_create"] != false || !reflect.DeepEqual(body["issue_ids"], []any{"i-1"}) {
		t.Errorf("body %v", body)
	}
	_, _ = c.PreviewTrigger(context.Background(), "mul_x", "ws-1", multica.TriggerPreview{
		IsCreate: true, AssigneeType: "agent", AssigneeID: "a-1", Status: "todo", ProjectID: "p-1"})
	if _, _, _, body := w.last(); body["is_create"] != true || !reflect.DeepEqual(body["issue_ids"], []any{}) ||
		body["status"] != "todo" || body["project_id"] != "p-1" {
		t.Errorf("create body %v", body)
	}

	agents, err := c.PreviewComment(context.Background(), "mul_x", "ws-1", "i-1", "Hola @Revisor")
	if err != nil || !reflect.DeepEqual(agents, []multica.PreviewAgent{{ID: "a-2", Name: "Revisor", Source: "mention_agent"}}) {
		t.Fatalf("trigger-preview: %+v %v", agents, err)
	}
}

func TestStatusEndpoints(t *testing.T) {
	_, c := wireServer(t, map[string]route{
		"GET /api/issues/i-1/active-task": {200, `{"tasks":[{"id":"t-1","agent_id":"a-1","issue_id":"i-1","status":"running","started_at":"2026-12-09T10:00:00Z"}]}`},
		"GET /api/issues/i-1/task-runs":   {200, `[{"id":"t-0","agent_id":"a-1","issue_id":"i-1","status":"failed","completed_at":"2026-12-09T09:00:00Z","error":"boom"}]`},
		"GET /api/working-agents":         {200, `[{"id":"a-1","name":"Ingeniero","running_task_count":2,"issue_ids":["i-1","i-2"]}]`},
		"GET /api/issues/child-progress":  {200, `{"progress":[{"parent_issue_id":"i-1","total":3,"done":1}]}`},
	})
	ctx := context.Background()
	active, err := c.ActiveTasks(ctx, "mul_x", "ws-1", "i-1")
	if err != nil || len(active) != 1 || active[0].Status != "running" || active[0].AgentID != "a-1" || active[0].StartedAt.IsZero() {
		t.Fatalf("active: %+v %v", active, err)
	}
	runs, err := c.TaskRuns(ctx, "mul_x", "ws-1", "i-1")
	if err != nil || len(runs) != 1 || runs[0].Status != "failed" || runs[0].CompletedAt.IsZero() {
		t.Fatalf("runs: %+v %v", runs, err)
	}
	working, err := c.WorkingAgents(ctx, "mul_x", "ws-1")
	if err != nil || len(working) != 1 || working[0].RunningTasks != 2 || len(working[0].IssueIDs) != 2 {
		t.Fatalf("working: %+v %v", working, err)
	}
	prog, err := c.ChildProgress(ctx, "mul_x", "ws-1")
	if err != nil || prog["i-1"] != (multica.Progress{Total: 3, Done: 1}) {
		t.Fatalf("progress: %+v %v", prog, err)
	}
}

func TestDirectory(t *testing.T) {
	w, c := wireServer(t, map[string]route{
		"GET /api/workspaces/ws-1/members": {200, `[{"id":"m-1","user_id":"u-1","name":"Ana","email":"a@x","role":"member"}]`},
		"GET /api/agents":                  {200, `[{"id":"a-1","name":"Ingeniero","status":"idle","archived_at":null}]`},
		"GET /api/squads":                  {200, `[{"id":"s-1","name":"Equipo","leader_id":"a-1","archived_at":null}]`},
		"GET /api/projects":                {200, `{"projects":[{"id":"p-1","title":"Multica MCP"}],"total":1,"has_more":false}`},
	})
	ctx := context.Background()
	members, err := c.Members(ctx, "mul_x", "ws-1")
	if err != nil || !reflect.DeepEqual(members, []multica.Member{{UserID: "u-1", Name: "Ana", Role: "member"}}) {
		t.Fatalf("members: %+v %v", members, err)
	}
	agents, err := c.Agents(ctx, "mul_x", "ws-1")
	if err != nil || !reflect.DeepEqual(agents, []multica.Agent{{ID: "a-1", Name: "Ingeniero", Status: "idle"}}) {
		t.Fatalf("agents: %+v %v", agents, err)
	}
	if _, _, h, _ := w.last(); h.Get("X-Workspace-ID") != "ws-1" {
		t.Errorf("agents without workspace header")
	}
	squads, err := c.Squads(ctx, "mul_x", "ws-1")
	if err != nil || !reflect.DeepEqual(squads, []multica.Squad{{ID: "s-1", Name: "Equipo", LeaderID: "a-1"}}) {
		t.Fatalf("squads: %+v %v", squads, err)
	}
	projects, err := c.Projects(ctx, "mul_x", "ws-1")
	if err != nil || !reflect.DeepEqual(projects, []multica.Project{{ID: "p-1", Title: "Multica MCP"}}) {
		t.Fatalf("projects: %+v %v", projects, err)
	}
}

func TestOutcomeStarted(t *testing.T) {
	for status, want := range map[string]bool{"queued": true, "coalesced": true, "steered": true,
		"deferred": false, "blocked": false, "": false} {
		if got := (multica.Outcome{Status: status}).Started(); got != want {
			t.Errorf("%q: got %v, want %v", status, got, want)
		}
	}
}
