//go:build contract

// Contract test of the issue endpoints against a real Multica (the pinned
// version of test/contract/multica.env, or the one of MULTICA_CONTRACT_IMAGE): the
// directory, issues, comments, previews of runs and the workspace isolation.
// Run it with test/contract/run.sh.
// It needs MULTICA_CONTRACT_URL and MULTICA_CONTRACT_DEV_CODE.
package multica_test

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/Mikroways/multica-mcp/internal/multica"
)

// raw sends a request for the setup of the test and decodes the response.
func raw(t *testing.T, base, method, path, bearer, workspace string, in, out any) {
	t.Helper()
	var body io.Reader
	if in != nil {
		b, _ := json.Marshal(in)
		body = bytes.NewReader(b)
	}
	req, _ := http.NewRequest(method, base+path, body)
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+bearer)
	if workspace != "" {
		req.Header.Set("X-Workspace-ID", workspace)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	b, _ := io.ReadAll(resp.Body)
	if resp.StatusCode/100 != 2 {
		t.Fatalf("setup %s %s: %d", method, path, resp.StatusCode)
	}
	if out != nil {
		if err := json.Unmarshal(b, out); err != nil {
			t.Fatalf("setup %s %s: %v", method, path, err)
		}
	}
}

// contractUser creates a user with a workspace, a PAT, a runtime and an agent.
type contractUser struct {
	jwt, pat, ws, prefix, agent, project, userID string
}

func newContractUser(t *testing.T, c *multica.Client, base, code string) contractUser {
	t.Helper()
	ctx := context.Background()
	email := fmt.Sprintf("mcp-issues-%d@example.com", time.Now().UnixNano())
	if err := c.SendCode(ctx, email); err != nil {
		t.Fatal(err)
	}
	jwt, err := c.VerifyCode(ctx, email, code)
	if err != nil {
		t.Fatal(err)
	}
	var u contractUser
	u.jwt = jwt
	var ws struct {
		ID          string `json:"id"`
		IssuePrefix string `json:"issue_prefix"`
	}
	slug := fmt.Sprintf("mcp-issues-%d", time.Now().UnixNano())
	raw(t, base, http.MethodPost, "/api/workspaces", jwt, "", map[string]string{"name": "MCP issues", "slug": slug}, &ws)
	u.ws, u.prefix = ws.ID, ws.IssuePrefix
	tok, err := c.CreateToken(ctx, jwt, "Multica MCP contract", 1)
	if err != nil {
		t.Fatal(err)
	}
	u.pat = tok.Secret
	me, err := c.Me(ctx, u.pat)
	if err != nil {
		t.Fatal(err)
	}
	u.userID = me.ID

	var reg struct {
		Runtimes []struct {
			ID string `json:"id"`
		} `json:"runtimes"`
	}
	raw(t, base, http.MethodPost, "/api/daemon/register", jwt, "", map[string]any{
		"workspace_id": u.ws, "daemon_id": fmt.Sprintf("contract-%d", time.Now().UnixNano()),
		"device_name": "contract", "cli_version": "0.14.3",
		"runtimes": []map[string]string{{"name": "Claude", "type": "claude", "version": "1.0.0", "status": "online"}},
	}, &reg)
	if len(reg.Runtimes) == 0 {
		t.Fatal("no runtime")
	}
	var agent struct {
		ID string `json:"id"`
	}
	raw(t, base, http.MethodPost, "/api/agents", u.pat, u.ws, map[string]any{
		"name": "Contrato", "runtime_id": reg.Runtimes[0].ID, "visibility": "workspace",
	}, &agent)
	u.agent = agent.ID
	var project struct {
		ID string `json:"id"`
	}
	raw(t, base, http.MethodPost, "/api/projects", u.pat, u.ws, map[string]any{"title": "Proyecto contrato"}, &project)
	u.project = project.ID
	return u
}

// backlogOption returns the ID of the status backlog and whether it parks
// agents: an agent that gets an issue in a parked status does not start.
// Before v0.17.0, Multica has no parks_agent field and backlog always parks:
// configurable is false.
func backlogOption(t *testing.T, base string, u contractUser) (id string, parks, configurable bool) {
	t.Helper()
	var catalog struct {
		Statuses []struct {
			ID         string `json:"id"`
			Key        string `json:"key"`
			ParksAgent *bool  `json:"parks_agent"`
		} `json:"statuses"`
	}
	raw(t, base, http.MethodGet, "/api/issue-statuses", u.pat, u.ws, nil, &catalog)
	for _, s := range catalog.Statuses {
		if s.Key == "backlog" {
			return s.ID, s.ParksAgent == nil || *s.ParksAgent, s.ParksAgent != nil
		}
	}
	t.Fatalf("no backlog in the catalog: %+v", catalog)
	return "", false, false
}

// parkBacklog makes backlog park the agents, as an admin does. It does
// nothing in a version of Multica where backlog always parks.
func parkBacklog(t *testing.T, base string, u contractUser) {
	t.Helper()
	id, _, configurable := backlogOption(t, base, u)
	if !configurable {
		return
	}
	raw(t, base, http.MethodPatch, "/api/issue-statuses/"+id, u.pat, u.ws, map[string]bool{"parks_agent": true}, nil)
	if _, parks, _ := backlogOption(t, base, u); !parks {
		t.Fatal("backlog does not park after the change")
	}
}

// crear_issue asks for the confirmation only if the preview shows an agent.
// So in backlog the preview must say the same as the creation, when backlog
// parks the agents and when it does not.
func TestContractBacklog(t *testing.T) {
	base := os.Getenv("MULTICA_CONTRACT_URL")
	code := os.Getenv("MULTICA_CONTRACT_DEV_CODE")
	if base == "" || code == "" {
		t.Skip("MULTICA_CONTRACT_URL and MULTICA_CONTRACT_DEV_CODE are not set (use test/contract/run.sh)")
	}
	ctx := context.Background()
	c := multica.New(base, &http.Client{Timeout: 15 * time.Second}, "contract")
	u := newContractUser(t, c, base, code)

	// check compares the preview and the active tasks of a new issue with want.
	check := func(t *testing.T, title string, want []string) multica.Issue {
		t.Helper()
		ids, err := c.PreviewTrigger(ctx, u.pat, u.ws, multica.TriggerPreview{IsCreate: true,
			AssigneeType: "agent", AssigneeID: u.agent, Status: "backlog"})
		if err != nil || !slices.Equal(ids, want) {
			t.Fatalf("preview: %v %v, want %v", ids, err, want)
		}
		is, err := c.CreateIssue(ctx, u.pat, u.ws, multica.NewIssue{Title: title, Status: "backlog",
			AssigneeType: "agent", AssigneeID: u.agent})
		if err != nil || is.Status != "backlog" || is.AssigneeID != u.agent {
			t.Fatalf("create: %+v %v", is, err)
		}
		active, err := c.ActiveTasks(ctx, u.pat, u.ws, is.ID)
		var started []string
		for _, task := range active {
			started = append(started, task.AgentID)
		}
		if err != nil || !slices.Equal(started, want) {
			t.Fatalf("started: %v %v, want %v", started, err, want)
		}
		return is
	}

	t.Run("without parking the agent starts", func(t *testing.T) {
		_, parks, configurable := backlogOption(t, base, u)
		if !configurable {
			t.Skip("this Multica has no parks_agent (before v0.17.0): backlog always parks")
		}
		if parks {
			t.Fatal("backlog of a new workspace parks the agents: the contract changed")
		}
		check(t, "Contrato backlog sin freno", []string{u.agent})
	})

	t.Run("with parking the agent does not start", func(t *testing.T) {
		parkBacklog(t, base, u)
		is := check(t, "Contrato backlog con freno", nil)
		// Parking stops the assignment, not the comments.
		agents, err := c.PreviewComment(ctx, u.pat, u.ws, is.ID, "Sin menciones")
		if err != nil || len(agents) != 1 || agents[0].ID != u.agent || agents[0].Source != "issue_assignee" {
			t.Fatalf("preview of a comment: %+v %v", agents, err)
		}
		if _, _, err := c.AddComment(ctx, u.pat, u.ws, is.ID, "Sin menciones", "contract-key-backlog"); err != nil {
			t.Fatalf("comment: %v", err)
		}
		active, err := c.ActiveTasks(ctx, u.pat, u.ws, is.ID)
		if err != nil || len(active) != 1 || active[0].AgentID != u.agent {
			t.Fatalf("started by the comment: %+v %v", active, err)
		}
	})
}

func TestContractIssues(t *testing.T) {
	base := os.Getenv("MULTICA_CONTRACT_URL")
	code := os.Getenv("MULTICA_CONTRACT_DEV_CODE")
	if base == "" || code == "" {
		t.Skip("MULTICA_CONTRACT_URL and MULTICA_CONTRACT_DEV_CODE are not set (use test/contract/run.sh)")
	}
	ctx := context.Background()
	c := multica.New(base, &http.Client{Timeout: 15 * time.Second}, "contract")
	u := newContractUser(t, c, base, code)

	t.Run("directory", func(t *testing.T) {
		members, err := c.Members(ctx, u.pat, u.ws)
		if err != nil || !slices.ContainsFunc(members, func(m multica.Member) bool { return m.UserID == u.userID && m.Name != "" }) {
			t.Fatalf("members: %+v %v", members, err)
		}
		agents, err := c.Agents(ctx, u.pat, u.ws)
		if err != nil || !slices.ContainsFunc(agents, func(a multica.Agent) bool { return a.ID == u.agent && a.Name == "Contrato" }) {
			t.Fatalf("agents: %+v %v", agents, err)
		}
		if _, err := c.Squads(ctx, u.pat, u.ws); err != nil {
			t.Fatalf("squads: %v", err)
		}
		projects, err := c.Projects(ctx, u.pat, u.ws)
		if err != nil || !slices.Contains(projects, multica.Project{ID: u.project, Title: "Proyecto contrato", Status: "planned"}) {
			t.Fatalf("projects: %+v %v", projects, err)
		}
	})

	var parked multica.Issue // in backlog, assigned to a person: no run
	t.Run("create, read and list", func(t *testing.T) {
		ids, err := c.PreviewTrigger(ctx, u.pat, u.ws, multica.TriggerPreview{IsCreate: true,
			AssigneeType: "member", AssigneeID: u.userID, Status: "todo"})
		if err != nil || len(ids) != 0 {
			t.Fatalf("preview of a member: %v %v", ids, err)
		}
		ids, err = c.PreviewTrigger(ctx, u.pat, u.ws, multica.TriggerPreview{IsCreate: true,
			AssigneeType: "agent", AssigneeID: u.agent, Status: "todo"})
		if err != nil || !slices.Equal(ids, []string{u.agent}) {
			t.Fatalf("preview of an agent: %v %v", ids, err)
		}

		parked, err = c.CreateIssue(ctx, u.pat, u.ws, multica.NewIssue{Title: "Contrato estacionado", Description: "Detalle",
			Status: "backlog", Priority: "high", AssigneeType: "member", AssigneeID: u.userID, ProjectID: u.project})
		if err != nil || parked.ID == "" || !strings.HasPrefix(parked.Identifier, u.prefix+"-") || parked.Status != "backlog" ||
			parked.Priority != "high" || parked.AssigneeID != u.userID || parked.ProjectID != u.project ||
			parked.CreatorType != "member" || parked.CreatorID != u.userID || parked.CreatedAt.IsZero() {
			t.Fatalf("create: %+v %v", parked, err)
		}
		// Multica looks for a duplicate in the same project and parent.
		_, err = c.CreateIssue(ctx, u.pat, u.ws, multica.NewIssue{Title: "contrato  ESTACIONADO", Status: "backlog", ProjectID: u.project})
		var ae *multica.APIError
		if !asAPIError(err, &ae) || ae.Status != 409 || ae.Code != "active_duplicate_issue" {
			t.Fatalf("duplicate: %v", err)
		}
		_, err = c.CreateIssue(ctx, u.pat, u.ws, multica.NewIssue{Title: "Largo", Description: strings.Repeat("x", 65537)})
		if multica.StatusOf(err) != 413 || !asAPIError(err, &ae) || ae.Code != "field_too_long" {
			t.Fatalf("too long: %v", err)
		}

		got, err := c.GetIssue(ctx, u.pat, u.ws, strings.ToLower(parked.Identifier))
		if err != nil || got != parked {
			t.Fatalf("get by identifier: %+v %v", got, err)
		}
		if _, err := c.GetIssue(ctx, u.pat, u.ws, u.prefix+"-99999"); multica.StatusOf(err) != 404 {
			t.Fatalf("missing issue: %v", err)
		}
		list, err := c.ListIssues(ctx, u.pat, u.ws, multica.IssueFilter{Categories: []string{"unstarted", "started"},
			AssigneeType: "member", AssigneeID: u.userID, ProjectID: u.project, Limit: 5})
		if err != nil || list.Total != 1 || len(list.Issues) != 1 || list.Issues[0].ID != parked.ID ||
			list.Issues[0].CreatorType != "member" || list.Issues[0].CreatorID != u.userID {
			t.Fatalf("list: %+v %v", list, err)
		}
		list, err = c.ListIssues(ctx, u.pat, u.ws, multica.IssueFilter{Statuses: []string{"done"}, Limit: 5})
		if err != nil || list.Total != 0 {
			t.Fatalf("list done: %+v %v", list, err)
		}
	})

	t.Run("assign starts the agent", func(t *testing.T) {
		is, err := c.CreateIssue(ctx, u.pat, u.ws, multica.NewIssue{Title: "Contrato asignar", Status: "todo"})
		if err != nil {
			t.Fatal(err)
		}
		// preview-trigger takes only UUIDs.
		ids, err := c.PreviewTrigger(ctx, u.pat, u.ws, multica.TriggerPreview{IssueIDs: []string{is.Identifier},
			AssigneeType: "agent", AssigneeID: u.agent})
		if err != nil || len(ids) != 0 {
			t.Fatalf("preview with an identifier: %v %v", ids, err)
		}
		ids, err = c.PreviewTrigger(ctx, u.pat, u.ws, multica.TriggerPreview{IssueIDs: []string{is.ID},
			AssigneeType: "agent", AssigneeID: u.agent})
		if err != nil || !slices.Equal(ids, []string{u.agent}) {
			t.Fatalf("preview: %v %v", ids, err)
		}
		got, out, err := c.AssignIssue(ctx, u.pat, u.ws, is.ID, "agent", u.agent)
		if err != nil || got.AssigneeID != u.agent || out == nil || out.TargetID != u.agent || !out.Started() {
			t.Fatalf("assign: %+v %+v %v", got, out, err)
		}
		active, err := c.ActiveTasks(ctx, u.pat, u.ws, is.ID)
		if err != nil || len(active) != 1 || active[0].AgentID != u.agent || active[0].IssueID != is.ID {
			t.Fatalf("active: %+v %v", active, err)
		}
		runs, err := c.TaskRuns(ctx, u.pat, u.ws, is.ID)
		if err != nil || len(runs) == 0 {
			t.Fatalf("runs: %+v %v", runs, err)
		}
		if _, err := c.WorkingAgents(ctx, u.pat, u.ws); err != nil {
			t.Fatalf("working agents: %v", err)
		}
		if _, err := c.ChildProgress(ctx, u.pat, u.ws); err != nil {
			t.Fatalf("child progress: %v", err)
		}
		_, out, err = c.AssignIssue(ctx, u.pat, u.ws, is.ID, "member", u.userID)
		if err != nil || out != nil {
			t.Fatalf("assign to a member: %+v %v", out, err)
		}
	})

	t.Run("comments", func(t *testing.T) {
		agents, err := c.PreviewComment(ctx, u.pat, u.ws, parked.ID, "Sin menciones")
		if err != nil || len(agents) != 0 {
			t.Fatalf("preview without mentions: %+v %v", agents, err)
		}
		mention := fmt.Sprintf("Mirá [@Contrato](mention://agent/%s)", u.agent)
		agents, err = c.PreviewComment(ctx, u.pat, u.ws, parked.ID, mention)
		if err != nil || len(agents) != 1 || agents[0].ID != u.agent || agents[0].Name != "Contrato" || agents[0].Source != "mention_agent" {
			t.Fatalf("preview with a mention: %+v %v", agents, err)
		}
		cm, outs, err := c.AddComment(ctx, u.pat, u.ws, parked.ID, mention, "contract-key-1")
		if err != nil || cm.ID == "" || len(outs) != 1 || outs[0].TargetID != u.agent || !outs[0].Started() {
			t.Fatalf("comment: %+v %+v %v", cm, outs, err)
		}
		again, _, err := c.AddComment(ctx, u.pat, u.ws, parked.ID, mention, "contract-key-1")
		if err != nil || again.ID != cm.ID {
			t.Fatalf("idempotent replay: %+v %v", again, err)
		}
		list, more, err := c.LatestComments(ctx, u.pat, u.ws, parked.ID, 2, time.Time{})
		if err != nil || more || len(list) != 1 || list[0].ID != cm.ID || list[0].AuthorID != u.userID ||
			list[0].AuthorType != "member" || list[0].Content != mention || list[0].CreatedAt.IsZero() {
			t.Fatalf("list comments: %+v %v %v", list, more, err)
		}
	})

	// ver_issue shows the last comments in order of time. Multica gives whole
	// threads: here the newest comment is a reply in the oldest thread.
	t.Run("latest comments", func(t *testing.T) {
		is, err := c.CreateIssue(ctx, u.pat, u.ws, multica.NewIssue{Title: "Contrato hilos", Status: "backlog"})
		if err != nil {
			t.Fatal(err)
		}
		add := func(content, parent string) (id string) {
			t.Helper()
			var out struct {
				ID string `json:"id"`
			}
			in := map[string]any{"content": content}
			if parent != "" {
				in["parent_id"] = parent
			}
			raw(t, base, http.MethodPost, "/api/issues/"+is.ID+"/comments", u.pat, u.ws, in, &out)
			time.Sleep(1100 * time.Millisecond) // Multica gives the time in seconds
			return out.ID
		}
		long := strings.Repeat("x", 500)
		first := add("uno", "")
		second := add(long, "")
		third := add("tres", "")
		reply := add("respuesta", first)
		ids := func(list []multica.Comment) (out []string) {
			for _, cm := range list {
				out = append(out, cm.ID)
			}
			return out
		}
		list, more, err := c.LatestComments(ctx, u.pat, u.ws, is.ID, 3, time.Time{})
		if err != nil || !more || !slices.Equal(ids(list), []string{second, third, reply}) || list[0].Content != long || list[0].Truncated {
			t.Fatalf("last 3: %+v %v %v", list, more, err)
		}
		from := list[1].CreatedAt.Time // of the third comment, cut to the second
		list, more, err = c.LatestComments(ctx, u.pat, u.ws, is.ID, 50, from)
		if err != nil || more || !slices.Equal(ids(list), []string{third, reply}) {
			t.Fatalf("from %s: %+v %v %v", from, list, more, err)
		}
		list, more, err = c.LatestComments(ctx, u.pat, u.ws, is.ID, 1, from)
		if err != nil || !more || !slices.Equal(ids(list), []string{reply}) {
			t.Fatalf("last 1 from %s: %+v %v %v", from, list, more, err)
		}
		// A deleted comment with a reply stays without content: it does not count.
		raw(t, base, http.MethodDelete, "/api/comments/"+first, u.pat, u.ws, nil, nil)
		list, more, err = c.LatestComments(ctx, u.pat, u.ws, is.ID, 50, time.Time{})
		if err != nil || more || !slices.Equal(ids(list), []string{second, third, reply}) {
			t.Fatalf("after a delete: %+v %v %v", list, more, err)
		}
	})

	// The tools ask for one page with limit and offset, and use total.
	t.Run("pages", func(t *testing.T) {
		var made []string // the newest first, as the list
		for i := range 3 {
			is, err := c.CreateIssue(ctx, u.pat, u.ws, multica.NewIssue{Title: fmt.Sprintf("Contrato página %d", i), Status: "cancelled"})
			if err != nil {
				t.Fatal(err)
			}
			made = append([]string{is.ID}, made...)
		}
		f := multica.IssueFilter{Statuses: []string{"cancelled"}, Limit: 2}
		first, err := c.ListIssues(ctx, u.pat, u.ws, f)
		if err != nil || first.Total != 3 || len(first.Issues) != 2 || first.Issues[0].ID != made[0] || first.Issues[1].ID != made[1] {
			t.Fatalf("page 1: %+v %v", first, err)
		}
		f.Offset = 2
		second, err := c.ListIssues(ctx, u.pat, u.ws, f)
		if err != nil || second.Total != 3 || len(second.Issues) != 1 || second.Issues[0].ID != made[2] {
			t.Fatalf("page 2: %+v %v", second, err)
		}
		f.Offset = 4
		out, err := c.ListIssues(ctx, u.pat, u.ws, f)
		if err != nil || out.Total != 3 || len(out.Issues) != 0 {
			t.Fatalf("out of range: %+v %v", out, err)
		}
	})

	// buscar_issues asks for one page with limit+1 and offset: the search has no total.
	t.Run("search", func(t *testing.T) {
		mk := func(in multica.NewIssue) multica.Issue {
			t.Helper()
			is, err := c.CreateIssue(ctx, u.pat, u.ws, in)
			if err != nil {
				t.Fatal(err)
			}
			return is
		}
		inTitle := mk(multica.NewIssue{Title: "Contrato buscable en título", Status: "todo"})
		inDesc := mk(multica.NewIssue{Title: "Contrato descripción", Description: "Texto buscable acá", Status: "todo", ProjectID: u.project})
		closed := mk(multica.NewIssue{Title: "Contrato buscable cerrado", Status: "done"})
		inComment := mk(multica.NewIssue{Title: "Contrato comentario", Status: "todo"})
		if _, _, err := c.AddComment(ctx, u.pat, u.ws, inComment.ID, "Un comentario buscable", "contract-key-search"); err != nil {
			t.Fatal(err)
		}
		source := func(list []multica.FoundIssue) map[string]string {
			m := map[string]string{}
			for _, f := range list {
				m[f.ID] = f.MatchSource
			}
			return m
		}

		open, err := c.SearchIssues(ctx, u.pat, u.ws, multica.SearchFilter{Query: "buscable", Limit: 21})
		got := source(open)
		if err != nil || len(open) != 3 || got[inTitle.ID] != "title" || got[inDesc.ID] != "description" ||
			got[inComment.ID] != "comment" || open[0].Identifier == "" || open[0].Status == "" ||
			open[0].CreatorType != "member" || open[0].CreatorID != u.userID || open[0].CreatedAt.IsZero() || open[0].UpdatedAt.IsZero() {
			t.Fatalf("open: %+v %v", open, err)
		}
		if _, ok := got[closed.ID]; ok {
			t.Fatalf("a done issue without include_closed: %+v", open)
		}
		all, err := c.SearchIssues(ctx, u.pat, u.ws, multica.SearchFilter{Query: "buscable", IncludeClosed: true, Limit: 21})
		if err != nil || len(all) != 4 || source(all)[closed.ID] != "title" {
			t.Fatalf("include_closed: %+v %v", all, err)
		}

		// buscar_issues filters by date in the MCP: every result has both dates.
		for _, f := range all {
			if f.CreatedAt.IsZero() || f.UpdatedAt.Before(f.CreatedAt.Time) {
				t.Errorf("dates of %s: created %v, updated %v", f.Identifier, f.CreatedAt, f.UpdatedAt)
			}
		}

		// limit and offset make pages in a stable order.
		first, err := c.SearchIssues(ctx, u.pat, u.ws, multica.SearchFilter{Query: "buscable", IncludeClosed: true, Limit: 3})
		if err != nil || len(first) != 3 {
			t.Fatalf("page 1: %+v %v", first, err)
		}
		second, err := c.SearchIssues(ctx, u.pat, u.ws, multica.SearchFilter{Query: "buscable", IncludeClosed: true, Limit: 3, Offset: 3})
		if err != nil || len(second) != 1 || slices.ContainsFunc(first, func(f multica.FoundIssue) bool { return f.ID == second[0].ID }) {
			t.Fatalf("page 2: %+v %v", second, err)
		}
		// Multica takes at most 50 (issue.go:1328-1330): a larger limit is not an error.
		if _, err := c.SearchIssues(ctx, u.pat, u.ws, multica.SearchFilter{Query: "buscable", Limit: 51}); err != nil {
			t.Fatalf("limit 51: %v", err)
		}

		inProject, err := c.SearchIssues(ctx, u.pat, u.ws, multica.SearchFilter{Query: "buscable", ProjectID: u.project, Limit: 21})
		if err != nil || len(inProject) != 1 || inProject[0].ID != inDesc.ID {
			t.Fatalf("project: %+v %v", inProject, err)
		}

		// An identifier finds that issue; with an offset, nothing.
		byID, err := c.SearchIssues(ctx, u.pat, u.ws, multica.SearchFilter{Query: strings.ToLower(inComment.Identifier), Limit: 21})
		if err != nil || len(byID) != 1 || byID[0].ID != inComment.ID {
			t.Fatalf("identifier: %+v %v", byID, err)
		}
		byID, err = c.SearchIssues(ctx, u.pat, u.ws, multica.SearchFilter{Query: inComment.Identifier, Limit: 21, Offset: 20})
		if err != nil || len(byID) != 0 {
			t.Fatalf("identifier, page 2: %+v %v", byID, err)
		}

		none, err := c.SearchIssues(ctx, u.pat, u.ws, multica.SearchFilter{Query: "inexistente-zzz", Limit: 21})
		if err != nil || len(none) != 0 {
			t.Fatalf("no results: %+v %v", none, err)
		}
		if _, err := c.SearchIssues(ctx, u.pat, u.ws, multica.SearchFilter{Query: "buscable", ProjectID: "not-a-uuid"}); multica.StatusOf(err) != 400 {
			t.Fatalf("bad project: %v", err)
		}
	})

	t.Run("other workspace", func(t *testing.T) {
		if _, err := c.ListIssues(ctx, u.pat, "00000000-0000-0000-0000-000000000000", multica.IssueFilter{}); multica.StatusOf(err) != 404 {
			t.Fatalf("not a member: %v", err)
		}
	})
}
