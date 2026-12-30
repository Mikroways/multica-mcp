//go:build contract

// Contract test of the reads of uso_personas (LABSMW-239) against a real
// Multica: a comment sets updated_at of its issue, the authors of the
// comments, the creator facet, the order by creation, and the attribution of
// the runs of an autopilot and of a wakeup, and the runs of an archived agent.
// Run it with test/contract/run.sh.
package multica_test

import (
	"context"
	"net/http"
	"os"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/Mikroways/multica-mcp/internal/multica"
)

func TestContractUsage(t *testing.T) {
	base := os.Getenv("MULTICA_CONTRACT_URL")
	code := os.Getenv("MULTICA_CONTRACT_DEV_CODE")
	if base == "" || code == "" {
		t.Skip("MULTICA_CONTRACT_URL and MULTICA_CONTRACT_DEV_CODE are not set (use test/contract/run.sh)")
	}
	ctx := context.Background()
	c := multica.New(base, &http.Client{Timeout: 15 * time.Second}, "contract")
	u := newContractUser(t, c, base, code)
	openEnd := time.Date(9999, 12, 31, 23, 59, 59, 0, time.UTC)

	var issues []multica.Issue
	for _, title := range []string{"Uso A", "Uso B"} {
		is, err := c.CreateIssue(ctx, u.pat, u.ws, multica.NewIssue{Title: title, Status: "backlog"})
		if err != nil {
			t.Fatal(err)
		}
		issues = append(issues, is)
	}
	a, b := issues[0], issues[1]
	if _, _, err := c.AddComment(ctx, u.pat, u.ws, a.ID, "Comentario viejo", "contract-usage-0"); err != nil {
		t.Fatal(err)
	}
	// Multica gives the times in seconds: this waits for another second.
	time.Sleep(2 * time.Second)
	first, _, err := c.AddComment(ctx, u.pat, u.ws, a.ID, "Comentario nuevo", "contract-usage-1")
	if err != nil || first.CreatedAt.IsZero() {
		t.Fatalf("comment: %+v %v", first, err)
	}
	from := first.CreatedAt.Time

	t.Run("a comment updates its issue", func(t *testing.T) {
		q := multica.TableQuery{DateField: "updated_at", Start: from, End: openEnd, Sort: "created_at"}
		page, err := c.IssueTableRows(ctx, u.pat, u.ws, q, 50, "")
		if err != nil || len(page.Issues) != 1 || page.Issues[0].ID != a.ID {
			t.Fatalf("issues updated since the comment: %+v %v", page, err)
		}
	})

	t.Run("order by creation", func(t *testing.T) {
		q := multica.TableQuery{Sort: "created_at"}
		page, err := c.IssueTableRows(ctx, u.pat, u.ws, q, 1, "")
		if err != nil || len(page.Issues) != 1 || page.Issues[0].ID != b.ID || page.NextCursor == "" {
			t.Fatalf("page 1: %+v %v", page, err)
		}
		// The limit can change between pages.
		page, err = c.IssueTableRows(ctx, u.pat, u.ws, q, 2, page.NextCursor)
		if err != nil || len(page.Issues) != 1 || page.Issues[0].ID != a.ID || page.NextCursor != "" {
			t.Fatalf("page 2: %+v %v", page, err)
		}
	})

	t.Run("authors of the comments", func(t *testing.T) {
		list, more, err := c.CommentAuthors(ctx, u.pat, u.ws, a.ID, from)
		if err != nil || more || len(list) != 1 || list[0].AuthorType != "member" || list[0].AuthorID != u.userID ||
			!list[0].CreatedAt.Equal(from) {
			t.Fatalf("since the new comment: %+v %v %v", list, more, err)
		}
		if list, _, err = c.CommentAuthors(ctx, u.pat, u.ws, a.ID, from.Add(-time.Hour)); err != nil || len(list) != 2 {
			t.Fatalf("all: %+v %v", list, err)
		}
		if list, _, err = c.CommentAuthors(ctx, u.pat, u.ws, b.ID, from.Add(-time.Hour)); err != nil || len(list) != 0 {
			t.Fatalf("no comments: %+v %v", list, err)
		}
	})

	t.Run("creators", func(t *testing.T) {
		q := multica.TableQuery{DateField: "created_at", Start: from.Add(-time.Hour), End: from.Add(time.Hour)}
		f, err := c.IssueTableFacets(ctx, u.pat, u.ws, q, "creator")
		if err != nil || !slices.Equal(f.Creator, []multica.FacetCount{{Key: "member:" + u.userID, Count: 2}}) {
			t.Fatalf("creators: %+v %v", f, err)
		}
	})

	// The webhook of an autopilot is trigger_owner, with its creator as the
	// originator: that person did not start the run.
	t.Run("a run of an autopilot", func(t *testing.T) {
		var pilot struct {
			ID string `json:"id"`
		}
		raw(t, base, http.MethodPost, "/api/autopilots", u.pat, u.ws, map[string]any{
			"title": "Contrato", "description": "Contrato", "assignee_id": u.agent, "execution_mode": "run_only"}, &pilot)
		var trigger struct {
			Token string `json:"webhook_token"`
		}
		raw(t, base, http.MethodPost, "/api/autopilots/"+pilot.ID+"/triggers", u.pat, u.ws, map[string]any{"kind": "webhook"}, &trigger)
		if trigger.Token == "" {
			t.Fatal("no webhook")
		}
		// An error of http.Post has the URL, and the URL has the token.
		resp, err := http.Post(base+"/api/webhooks/autopilots/"+trigger.Token, "application/json", strings.NewReader(`{"event":"contract"}`))
		if err != nil {
			t.Fatal("the webhook does not answer")
		}
		resp.Body.Close()
		if resp.StatusCode/100 != 2 {
			t.Fatalf("webhook: %d", resp.StatusCode)
		}
		at := lastRun(t, c, u, 1)
		if at.Source != "trigger_owner" || at.Originator == nil || at.Originator.ID != u.userID {
			t.Fatalf("attribution: %+v", at)
		}
		if at.Evidence == nil || at.Evidence.Kind != "autopilot_run" {
			t.Fatalf("evidence: %+v", at.Evidence)
		}
	})

	// A wakeup of an issue is trigger_owner too: only its evidence tells it
	// apart from an autopilot.
	t.Run("a run of a wakeup", func(t *testing.T) {
		var wakeup struct {
			ID string `json:"id"`
		}
		path := "/api/issues/" + b.ID + "/wakeups"
		raw(t, base, http.MethodPost, path, u.pat, u.ws, map[string]any{
			"agent_id": u.agent, "instruction": "Contrato", "kind": "at", "after_seconds": 3600}, &wakeup)
		raw(t, base, http.MethodPost, path+"/"+wakeup.ID+"/trigger", u.pat, u.ws, map[string]any{}, nil)
		at := lastRun(t, c, u, 2)
		if at.Source != "trigger_owner" || at.Evidence == nil || at.Evidence.Kind != "issue_wakeup" {
			t.Fatalf("attribution: %+v %+v", at, at.Evidence)
		}
	})

	// The end of the sub-issues wakes the agent of the issue: Multica names the
	// person who created the issue as if they had started the run.
	t.Run("a run of a wakeup of the system", func(t *testing.T) {
		parent, err := c.CreateIssue(ctx, u.pat, u.ws, multica.NewIssue{Title: "Uso padre", Status: "in_progress", AssigneeType: "agent", AssigneeID: u.agent})
		if err != nil {
			t.Fatal(err)
		}
		lastRun(t, c, u, 3)
		// A run that waits to start takes the wakeup: this one ends first.
		page, err := c.AgentTasks(ctx, u.pat, u.ws, u.agent, 1, "", true)
		if err != nil || len(page.Runs) != 1 {
			t.Fatalf("runs: %+v %v", page, err)
		}
		raw(t, base, http.MethodPost, "/api/issues/"+parent.ID+"/tasks/"+page.Runs[0].ID+"/cancel", u.pat, u.ws, map[string]any{}, nil)
		var child struct {
			ID string `json:"id"`
		}
		raw(t, base, http.MethodPost, "/api/issues", u.pat, u.ws, map[string]any{"title": "Uso hijo", "status": "todo", "parent_issue_id": parent.ID}, &child)
		raw(t, base, http.MethodPut, "/api/issues/"+child.ID, u.pat, u.ws, map[string]any{"status": "done"}, nil)
		at := lastRun(t, c, u, 4)
		if at.Source != "direct_human" || at.Evidence == nil || at.Evidence.Kind != "issue_wakeup" {
			t.Fatalf("attribution: %+v %+v", at, at.Evidence)
		}
	})

	// The last one: it archives the agent.
	t.Run("an archived agent", func(t *testing.T) {
		raw(t, base, http.MethodPost, "/api/agents/"+u.agent+"/archive", u.pat, u.ws, map[string]any{}, nil)
		has := func(list []multica.Agent, err error) bool {
			t.Helper()
			if err != nil {
				t.Fatal(err)
			}
			return slices.ContainsFunc(list, func(a multica.Agent) bool { return a.ID == u.agent })
		}
		if has(c.Agents(ctx, u.pat, u.ws)) || !has(c.AllAgents(ctx, u.pat, u.ws)) {
			t.Fatal("the archived agent is only in the list of all the agents")
		}
		if page, err := c.AgentTasks(ctx, u.pat, u.ws, u.agent, 10, "", true); err != nil || len(page.Runs) != 4 {
			t.Fatalf("runs of the archived agent: %+v %v", page, err)
		}
	})
}

// LABSMW-258: Multica writes the error of a failed run as a comment of the
// agent, and only its type tells it apart from a comment that the agent wrote.
func TestContractFailedRunComment(t *testing.T) {
	base := os.Getenv("MULTICA_CONTRACT_URL")
	code := os.Getenv("MULTICA_CONTRACT_DEV_CODE")
	if base == "" || code == "" {
		t.Skip("MULTICA_CONTRACT_URL and MULTICA_CONTRACT_DEV_CODE are not set (use test/contract/run.sh)")
	}
	ctx := context.Background()
	c := multica.New(base, &http.Client{Timeout: 15 * time.Second}, "contract")
	u := newContractUser(t, c, base, code)

	is, err := c.CreateIssue(ctx, u.pat, u.ws, multica.NewIssue{Title: "Uso falla", Status: "todo", AssigneeType: "agent", AssigneeID: u.agent})
	if err != nil {
		t.Fatal(err)
	}
	lastRun(t, c, u, 1)
	runtimes, err := c.Runtimes(ctx, u.pat, u.ws)
	if err != nil || len(runtimes) != 1 {
		t.Fatalf("runtimes: %+v %v", runtimes, err)
	}
	// The daemon takes the run and says that it failed.
	var claim struct {
		Task *struct {
			ID string `json:"id"`
		} `json:"task"`
	}
	raw(t, base, http.MethodPost, "/api/daemon/runtimes/"+runtimes[0].ID+"/tasks/claim", u.jwt, "", map[string]any{}, &claim)
	if claim.Task == nil {
		t.Fatal("no run to take")
	}
	raw(t, base, http.MethodPost, "/api/daemon/tasks/"+claim.Task.ID+"/fail", u.jwt, "",
		map[string]any{"error": "Error inventado", "failure_reason": "agent_error"}, nil)
	if _, _, err := c.AddComment(ctx, u.pat, u.ws, is.ID, "Comentario", "contract-usage-failed"); err != nil {
		t.Fatal(err)
	}

	list, _, err := c.CommentAuthors(ctx, u.pat, u.ws, is.ID, time.Now().Add(-time.Hour))
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, cm := range list {
		got = append(got, cm.AuthorType+" "+cm.Type)
	}
	// Both can have the same second.
	slices.Sort(got)
	if !slices.Equal(got, []string{"agent system", "member comment"}) {
		t.Fatalf("comments: %q", got)
	}
}

// lastRun waits for the agent of u to have n runs, and returns the attribution
// of the last one.
func lastRun(t *testing.T, c *multica.Client, u contractUser, n int) multica.Attribution {
	t.Helper()
	for end := time.Now().Add(20 * time.Second); time.Now().Before(end); time.Sleep(300 * time.Millisecond) {
		page, err := c.AgentTasks(context.Background(), u.pat, u.ws, u.agent, 10, "", true)
		if err != nil {
			t.Fatal(err)
		}
		if len(page.Runs) == n && page.Runs[0].Attribution != nil {
			return *page.Runs[0].Attribution
		}
	}
	t.Fatalf("the agent does not have %d runs", n)
	return multica.Attribution{}
}
