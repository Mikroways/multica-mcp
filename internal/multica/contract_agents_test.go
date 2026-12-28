//go:build contract

// Contract test of the agent endpoints of listar_agentes and
// historial_ejecuciones (LABSMW-215) against a real Multica: the fields of
// the allow-list, the runs with their attribution and cursor, and the
// visibility of a private agent for a member that is not its owner.
// Run it with test/contract/run.sh.
package multica_test

import (
	"context"
	"fmt"
	"net/http"
	"os"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/Mikroways/multica-mcp/internal/multica"
)

// joinAsMember creates a user, invites the user to the workspace of owner as
// a member and accepts the invitation. It returns the PAT of the new user.
func joinAsMember(t *testing.T, c *multica.Client, base, code string, owner contractUser) string {
	t.Helper()
	ctx := context.Background()
	email := fmt.Sprintf("mcp-member-%d@example.com", time.Now().UnixNano())
	if err := c.SendCode(ctx, email); err != nil {
		t.Fatal(err)
	}
	jwt, err := c.VerifyCode(ctx, email, code)
	if err != nil {
		t.Fatal(err)
	}
	raw(t, base, http.MethodPost, "/api/workspaces/"+owner.ws+"/members", owner.jwt, owner.ws,
		map[string]string{"email": email, "role": "member"}, nil)
	var invitations []struct {
		ID          string `json:"id"`
		WorkspaceID string `json:"workspace_id"`
	}
	raw(t, base, http.MethodGet, "/api/invitations", jwt, "", nil, &invitations)
	i := slices.IndexFunc(invitations, func(v struct {
		ID          string `json:"id"`
		WorkspaceID string `json:"workspace_id"`
	}) bool {
		return v.WorkspaceID == owner.ws
	})
	if i < 0 {
		t.Fatalf("no invitation: %+v", invitations)
	}
	raw(t, base, http.MethodPost, "/api/invitations/"+invitations[i].ID+"/accept", jwt, "", nil, nil)
	tok, err := c.CreateToken(ctx, jwt, "Multica MCP contract member", 1)
	if err != nil {
		t.Fatal(err)
	}
	return tok.Secret
}

func TestContractAgents(t *testing.T) {
	base := os.Getenv("MULTICA_CONTRACT_URL")
	code := os.Getenv("MULTICA_CONTRACT_DEV_CODE")
	if base == "" || code == "" {
		t.Skip("MULTICA_CONTRACT_URL and MULTICA_CONTRACT_DEV_CODE are not set (use test/contract/run.sh)")
	}
	ctx := context.Background()
	c := multica.New(base, &http.Client{Timeout: 15 * time.Second}, "contract")
	u := newContractUser(t, c, base, code)

	// A private agent of the owner, with instructions.
	var runtimeID string
	var agentRaw []map[string]any
	raw(t, base, http.MethodGet, "/api/agents?workspace_id="+u.ws, u.pat, u.ws, nil, &agentRaw)
	for _, a := range agentRaw {
		if a["id"] == u.agent {
			runtimeID, _ = a["runtime_id"].(string)
		}
	}
	var private struct {
		ID string `json:"id"`
	}
	raw(t, base, http.MethodPost, "/api/agents", u.pat, u.ws, map[string]any{
		"name": "Privado contrato", "runtime_id": runtimeID, "visibility": "private",
		"instructions": "instrucciones-de-contrato", "description": "Agente privado",
	}, &private)

	t.Run("agents keep only the allow-list", func(t *testing.T) {
		// The response of Multica has the instructions: the allow-list matters.
		raw(t, base, http.MethodGet, "/api/agents?workspace_id="+u.ws, u.pat, u.ws, nil, &agentRaw)
		found := false
		for _, a := range agentRaw {
			if _, ok := a["instructions"]; ok {
				found = true
			}
		}
		if !found {
			t.Fatalf("GET /api/agents has no instructions field: the contract changed")
		}
		agents, err := c.Agents(ctx, u.pat, u.ws)
		if err != nil {
			t.Fatal(err)
		}
		i := slices.IndexFunc(agents, func(a multica.Agent) bool { return a.ID == private.ID })
		if i < 0 {
			t.Fatalf("no private agent: %+v", agents)
		}
		a := agents[i]
		if a.Name != "Privado contrato" || a.Description != "Agente privado" || a.Visibility != "private" ||
			a.RuntimeID != runtimeID || a.OwnerID != u.userID || a.Status == "" {
			t.Fatalf("agent: %+v", a)
		}
		if s := fmt.Sprintf("%#v", agents); strings.Contains(s, "instrucciones-de-contrato") {
			t.Fatalf("the client kept the instructions")
		}
	})

	t.Run("runtimes", func(t *testing.T) {
		rts, err := c.Runtimes(ctx, u.pat, u.ws)
		if err != nil || !slices.ContainsFunc(rts, func(r multica.Runtime) bool { return r.ID == runtimeID && r.Name != "" }) {
			t.Fatalf("runtimes: %+v %v", rts, err)
		}
	})

	t.Run("runs with attribution and cursor", func(t *testing.T) {
		var issues []multica.Issue
		for _, title := range []string{"Contrato ejecución 1", "Contrato ejecución 2"} {
			is, err := c.CreateIssue(ctx, u.pat, u.ws, multica.NewIssue{Title: title, Status: "todo",
				AssigneeType: "agent", AssigneeID: u.agent})
			if err != nil {
				t.Fatal(err)
			}
			issues = append(issues, is)
		}
		page, err := c.AgentTasks(ctx, u.pat, u.ws, u.agent, 1, "", true)
		if err != nil || len(page.Runs) != 1 || page.NextCursor == "" {
			t.Fatalf("first page: %+v %v", page, err)
		}
		next, err := c.AgentTasks(ctx, u.pat, u.ws, u.agent, 1, page.NextCursor, true)
		if err != nil || len(next.Runs) != 1 || next.Runs[0].ID == page.Runs[0].ID {
			t.Fatalf("second page: %+v %v", next, err)
		}
		for _, r := range append(page.Runs, next.Runs...) {
			if r.AgentID != u.agent || r.CreatedAt.IsZero() || r.Status == "" ||
				!slices.ContainsFunc(issues, func(is multica.Issue) bool { return is.ID == r.IssueID }) {
				t.Errorf("run: %+v", r)
			}
			a := r.Attribution
			if a == nil || a.Source != "direct_human" || a.Originator == nil || a.Originator.ID != u.userID || a.Originator.Name == "" {
				t.Errorf("attribution: %+v", a)
			}
		}
		if !page.Runs[0].CreatedAt.After(next.Runs[0].CreatedAt.Time) && page.Runs[0].CreatedAt != next.Runs[0].CreatedAt {
			t.Errorf("not the most recent first")
		}
		// A cursor that only bounds the time: the runs before a time.
		at := page.Runs[0].CreatedAt.Add(time.Hour).Format(time.RFC3339Nano) + "|00000000-0000-0000-0000-000000000000"
		all, err := c.AgentTasks(ctx, u.pat, u.ws, u.agent, 200, at, true)
		if err != nil || len(all.Runs) < 2 || all.NextCursor != "" {
			t.Fatalf("time cursor: %+v %v", all, err)
		}
		before := page.Runs[0].CreatedAt.Add(-time.Hour).Format(time.RFC3339Nano) + "|00000000-0000-0000-0000-000000000000"
		none, err := c.AgentTasks(ctx, u.pat, u.ws, u.agent, 200, before, true)
		if err != nil || len(none.Runs) != 0 {
			t.Fatalf("old time cursor: %+v %v", none, err)
		}
	})

	t.Run("a member does not see a private agent of another user", func(t *testing.T) {
		pat := joinAsMember(t, c, base, code, u)
		agents, err := c.Agents(ctx, pat, u.ws)
		if err != nil || !slices.ContainsFunc(agents, func(a multica.Agent) bool { return a.ID == u.agent }) {
			t.Fatalf("agents of the member: %+v %v", agents, err)
		}
		if slices.ContainsFunc(agents, func(a multica.Agent) bool { return a.ID == private.ID }) {
			t.Fatalf("the member sees the private agent")
		}
		if _, err := c.AgentTasks(ctx, pat, u.ws, private.ID, 10, "", true); multica.StatusOf(err) != 403 {
			t.Fatalf("runs of the private agent: %v", err)
		}
		if page, err := c.AgentTasks(ctx, pat, u.ws, u.agent, 10, "", true); err != nil || len(page.Runs) == 0 {
			t.Fatalf("runs of the workspace agent: %+v %v", page, err)
		}
	})
}
