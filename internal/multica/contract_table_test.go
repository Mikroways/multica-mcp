//go:build contract

// Contract test of the issue table of Multica v0.14.3 (listar_issues with a
// date, and contar_issues): POST /api/issues/table/rows and /facets, and the
// status catalog. Run it with test/contract/run.sh.
package multica_test

import (
	"context"
	"net/http"
	"os"
	"slices"
	"testing"
	"time"

	"github.com/Mikroways/multica-mcp/internal/multica"
)

func TestContractIssueTable(t *testing.T) {
	base := os.Getenv("MULTICA_CONTRACT_URL")
	code := os.Getenv("MULTICA_CONTRACT_DEV_CODE")
	if base == "" || code == "" {
		t.Skip("MULTICA_CONTRACT_URL and MULTICA_CONTRACT_DEV_CODE are not set (use test/contract/run.sh)")
	}
	ctx := context.Background()
	c := multica.New(base, &http.Client{Timeout: 15 * time.Second}, "contract")
	u := newContractUser(t, c, base, code)

	// A custom status of the "started" category.
	raw(t, base, http.MethodPost, "/api/issue-statuses", u.pat, u.ws,
		map[string]string{"key": "contrato_qa", "name": "QA contrato", "category": "started", "color": "#888888"}, nil)

	before := time.Now().Add(-time.Minute)
	mk := func(in multica.NewIssue) multica.Issue {
		t.Helper()
		is, err := c.CreateIssue(ctx, u.pat, u.ws, in)
		if err != nil {
			t.Fatal(err)
		}
		return is
	}
	// This test needs an issue of an agent without a run: backlog must park.
	parkBacklog(t, base, u)
	a := mk(multica.NewIssue{Title: "Tabla A", Status: "backlog", AssigneeType: "agent", AssigneeID: u.agent, ProjectID: u.project})
	b := mk(multica.NewIssue{Title: "Tabla B", Status: "in_progress", AssigneeType: "member", AssigneeID: u.userID})
	cc := mk(multica.NewIssue{Title: "Tabla C", Status: "done", ProjectID: u.project})
	d := mk(multica.NewIssue{Title: "Tabla D", Status: "contrato_qa"})
	after := time.Now().Add(time.Minute)
	newestFirst := []string{d.ID, cc.ID, b.ID, a.ID}

	t.Run("timestamps", func(t *testing.T) {
		got, err := c.GetIssue(ctx, u.pat, u.ws, a.ID)
		if err != nil || got.CreatedAt.Before(before) || got.CreatedAt.After(after) || got.UpdatedAt.IsZero() {
			t.Fatalf("issue times: %+v %v", got, err)
		}
	})

	// In v0.14.3 "category" is the old seven-value behavior (todo,
	// in_progress, ...), not the lifecycle category: the custom status of
	// the "started" category says "in_progress".
	t.Run("status catalog", func(t *testing.T) {
		st, err := c.IssueStatuses(ctx, u.pat, u.ws)
		if err != nil || !slices.Contains(st, multica.IssueStatus{Key: "contrato_qa", Name: "QA contrato", Category: "in_progress"}) ||
			!slices.Contains(st, multica.IssueStatus{Key: "cancelled", Name: "Cancelled", Category: "cancelled"}) {
			t.Fatalf("statuses: %+v %v", st, err)
		}
	})

	t.Run("rows with a date, total and cursor", func(t *testing.T) {
		q := multica.TableQuery{DateField: "created_at", Start: before, End: after}
		first, err := c.IssueTableRows(ctx, u.pat, u.ws, q, 2, "")
		if err != nil || first.Total != 4 || len(first.Issues) != 2 || first.NextCursor == "" ||
			first.Issues[0].ID != newestFirst[0] || first.Issues[1].ID != newestFirst[1] {
			t.Fatalf("page 1: %+v %v", first, err)
		}
		is := first.Issues[0]
		if is.Identifier == "" || is.Status != "contrato_qa" || is.CreatorType != "member" || is.CreatorID != u.userID || is.CreatedAt.IsZero() || is.UpdatedAt.IsZero() {
			t.Fatalf("row: %+v", is)
		}
		// After the first page, Multica gives no total.
		second, err := c.IssueTableRows(ctx, u.pat, u.ws, q, 2, first.NextCursor)
		if err != nil || second.Total != 0 || len(second.Issues) != 2 || second.NextCursor != "" ||
			second.Issues[0].ID != newestFirst[2] || second.Issues[1].ID != newestFirst[3] {
			t.Fatalf("page 2: %+v %v", second, err)
		}
		// A cursor of another query is a 409.
		q2 := q
		q2.Statuses = []string{"done"}
		if _, err := c.IssueTableRows(ctx, u.pat, u.ws, q2, 2, first.NextCursor); multica.StatusOf(err) != 409 {
			t.Fatalf("cursor of another query: %v", err)
		}
		// The end is exclusive, the range of the past is empty.
		past, err := c.IssueTableRows(ctx, u.pat, u.ws, multica.TableQuery{DateField: "updated_at",
			Start: before.Add(-48 * time.Hour), End: before}, 20, "")
		if err != nil || past.Total != 0 || len(past.Issues) != 0 {
			t.Fatalf("past: %+v %v", past, err)
		}
		// The open ends of the tools.
		open, err := c.IssueTableRows(ctx, u.pat, u.ws, multica.TableQuery{DateField: "updated_at",
			Start: time.Unix(0, 0), End: time.Date(9999, 12, 31, 23, 59, 59, 0, time.UTC)}, 20, "")
		if err != nil || open.Total != 4 {
			t.Fatalf("open range: %+v %v", open, err)
		}
		// start must be before end.
		if _, err := c.IssueTableRows(ctx, u.pat, u.ws, multica.TableQuery{DateField: "updated_at", Start: after, End: before}, 20, ""); multica.StatusOf(err) != 400 {
			t.Fatalf("bad range: %v", err)
		}
	})

	t.Run("rows with filters", func(t *testing.T) {
		// "abiertos": unstarted and started, with the custom status.
		open, err := c.IssueTableRows(ctx, u.pat, u.ws, multica.TableQuery{
			Statuses: []string{"backlog", "todo", "in_progress", "in_review", "blocked", "contrato_qa"}}, 20, "")
		if err != nil || open.Total != 3 {
			t.Fatalf("open: %+v %v", open, err)
		}
		// listar_issues counts the pages after the first with facets: the
		// total uses every filter, also the statuses of the status facet.
		openCount, err := c.IssueTableFacets(ctx, u.pat, u.ws, multica.TableQuery{
			Statuses: []string{"backlog", "todo", "in_progress", "in_review", "blocked", "contrato_qa"}}, "status")
		if err != nil || openCount.Total != 3 {
			t.Fatalf("open count: %+v %v", openCount, err)
		}
		byAgent, err := c.IssueTableRows(ctx, u.pat, u.ws, multica.TableQuery{AssigneeType: "agent", AssigneeID: u.agent,
			DateField: "updated_at", Start: before, End: after}, 20, "")
		if err != nil || byAgent.Total != 1 || byAgent.Issues[0].ID != a.ID || byAgent.Issues[0].AssigneeType != "agent" {
			t.Fatalf("agent: %+v %v", byAgent, err)
		}
		byProject, err := c.IssueTableRows(ctx, u.pat, u.ws, multica.TableQuery{ProjectID: u.project}, 20, "")
		if err != nil || byProject.Total != 2 || byProject.Issues[0].ProjectID != u.project {
			t.Fatalf("project: %+v %v", byProject, err)
		}
	})

	t.Run("facets", func(t *testing.T) {
		f, err := c.IssueTableFacets(ctx, u.pat, u.ws, multica.TableQuery{DateField: "created_at", Start: before, End: after},
			"status", "assignee", "project")
		if err != nil || f.Total != 4 {
			t.Fatalf("facets: %+v %v", f, err)
		}
		count := func(values []multica.FacetCount, key string) int {
			for _, v := range values {
				if v.Key == key {
					return v.Count
				}
			}
			return 0
		}
		if count(f.Status, "backlog") != 1 || count(f.Status, "in_progress") != 1 || count(f.Status, "done") != 1 ||
			count(f.Status, "contrato_qa") != 1 {
			t.Errorf("status: %+v", f.Status)
		}
		if count(f.Assignee, "agent:"+u.agent) != 1 || count(f.Assignee, "member:"+u.userID) != 1 || count(f.Assignee, "__none__") != 2 {
			t.Errorf("assignee: %+v", f.Assignee)
		}
		if count(f.Project, u.project) != 2 || count(f.Project, "__none__") != 2 {
			t.Errorf("project: %+v", f.Project)
		}
		empty, err := c.IssueTableFacets(ctx, u.pat, u.ws, multica.TableQuery{DateField: "updated_at",
			Start: before.Add(-48 * time.Hour), End: before}, "status")
		if err != nil || empty.Total != 0 || len(empty.Status) != 0 {
			t.Fatalf("empty: %+v %v", empty, err)
		}
	})

	t.Run("other workspace", func(t *testing.T) {
		other := "00000000-0000-0000-0000-000000000000"
		if _, err := c.IssueTableRows(ctx, u.pat, other, multica.TableQuery{}, 20, ""); multica.StatusOf(err)/100 != 4 {
			t.Fatalf("rows: %v", err)
		}
		if _, err := c.IssueTableFacets(ctx, u.pat, other, multica.TableQuery{}, "status"); multica.StatusOf(err)/100 != 4 {
			t.Fatalf("facets: %v", err)
		}
		if _, err := c.IssueStatuses(ctx, u.pat, other); multica.StatusOf(err)/100 != 4 {
			t.Fatalf("statuses: %v", err)
		}
	})
}
