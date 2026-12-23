//go:build contract

// Contract test of listar_miembros and listar_proyectos (LABSMW-238) against
// a real Multica: the fields and the guests of the members, the pages of the
// projects and the count of issues by project and status.
// Run it with test/contract/run.sh.
package multica_test

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/Mikroways/multica-mcp/internal/multica"
)

func TestContractDirectory(t *testing.T) {
	base := os.Getenv("MULTICA_CONTRACT_URL")
	code := os.Getenv("MULTICA_CONTRACT_DEV_CODE")
	if base == "" || code == "" {
		t.Skip("MULTICA_CONTRACT_URL and MULTICA_CONTRACT_DEV_CODE are not set (use test/contract/run.sh)")
	}
	ctx := context.Background()
	c := multica.New(base, &http.Client{Timeout: 15 * time.Second}, "contract")
	u := newContractUser(t, c, base, code)

	t.Run("members", func(t *testing.T) {
		joinAsMember(t, c, base, code, u)
		var rows []map[string]any
		raw(t, base, http.MethodGet, "/api/workspaces/"+u.ws+"/members", u.pat, u.ws, nil, &rows)
		if len(rows) != 2 || rows[0]["email"] == nil || rows[0]["email"] == "" {
			t.Fatalf("%d members, or no email in the response: the contract changed", len(rows))
		}
		// The name of a person is an email: the client does not keep it.
		raw(t, base, http.MethodPatch, "/api/me", u.pat, "", map[string]string{"name": "ana.perez@correo.example"}, nil)
		members, err := c.Members(ctx, u.pat, u.ws)
		if err != nil || len(members) != 2 {
			t.Fatalf("members: %+v %v", members, err)
		}
		m := members[0]
		if m.UserID != u.userID || m.Name != "ana.perez" || m.Role != "owner" || time.Since(m.CreatedAt.Time).Abs() > time.Hour ||
			members[1].Role != "member" {
			t.Fatalf("members: %+v", members)
		}
		if s := fmt.Sprintf("%#v", members); strings.Contains(s, "@") {
			t.Fatal("the client kept an email")
		}
		me, err := c.Me(ctx, u.pat)
		if err != nil || me.Name != "ana.perez" || !strings.Contains(me.Email, "@") {
			t.Fatalf("me: name %q, %v", me.Name, err)
		}
	})

	// Multica hides a guest from a client without the capability.
	t.Run("guests", func(t *testing.T) {
		email := fmt.Sprintf("mcp-guest-%d@example.com", time.Now().UnixNano())
		if err := c.SendCode(ctx, email); err != nil {
			t.Fatal(err)
		}
		jwt, err := c.VerifyCode(ctx, email, code)
		if err != nil {
			t.Fatal(err)
		}
		raw(t, base, http.MethodPost, "/api/workspaces/"+u.ws+"/members", u.jwt, u.ws,
			map[string]any{"email": email, "role": "guest", "project_ids": []string{u.project}}, nil)
		id := guestInvitation(t, base, jwt, u.ws)
		raw(t, base, http.MethodPost, "/api/invitations/"+id+"/accept", jwt, "", nil, nil)
		var rows []map[string]any
		raw(t, base, http.MethodGet, "/api/workspaces/"+u.ws+"/members", u.pat, u.ws, nil, &rows)
		members, err := c.Members(ctx, u.pat, u.ws)
		if err != nil || len(members) != len(rows)+1 ||
			!slices.ContainsFunc(members, func(m multica.Member) bool { return m.Role == "guest" }) {
			t.Fatalf("%d members with the capability, %d without it: %+v %v", len(members), len(rows), members, err)
		}
	})

	t.Run("projects and counts", func(t *testing.T) {
		raw(t, base, http.MethodPost, "/api/issue-statuses", u.pat, u.ws,
			map[string]string{"key": "contrato_qa", "name": "QA contrato", "category": "started", "color": "#888888"}, nil)
		var empty struct {
			ID string `json:"id"`
		}
		// Multica compares created_at in seconds, then the title.
		time.Sleep(1100 * time.Millisecond)
		raw(t, base, http.MethodPost, "/api/projects", u.pat, u.ws, map[string]any{"title": "Vacío", "status": "paused"}, &empty)
		for i, st := range []string{"backlog", "backlog", "done", "cancelled", "contrato_qa"} {
			if _, err := c.CreateIssue(ctx, u.pat, u.ws, multica.NewIssue{Title: fmt.Sprintf("Conteo %d", i), Status: st, ProjectID: u.project}); err != nil {
				t.Fatal(err)
			}
		}
		if _, err := c.CreateIssue(ctx, u.pat, u.ws, multica.NewIssue{Title: "Sin proyecto", Status: "backlog"}); err != nil {
			t.Fatal(err)
		}

		first, err := c.ProjectPage(ctx, u.pat, u.ws, 1, 0)
		if err != nil || first.Total != 2 || !slices.Equal(first.Projects, []multica.Project{{ID: empty.ID, Title: "Vacío", Status: "paused"}}) {
			t.Fatalf("page 1: %+v %v", first, err)
		}
		second, err := c.ProjectPage(ctx, u.pat, u.ws, 1, 1)
		if err != nil || second.Total != 2 || !slices.Equal(second.Projects, []multica.Project{{ID: u.project, Title: "Proyecto contrato", Status: "planned"}}) {
			t.Fatalf("page 2: %+v %v", second, err)
		}
		past, err := c.ProjectPage(ctx, u.pat, u.ws, 1, 2)
		if err != nil || past.Total != 2 || len(past.Projects) != 0 {
			t.Fatalf("page 3: %+v %v", past, err)
		}

		counts, err := c.ProjectStatusCounts(ctx, u.pat, u.ws, []string{u.project, empty.ID})
		want := []multica.FacetCount{{Key: "backlog", Count: 2}, {Key: "done", Count: 1}, {Key: "cancelled", Count: 1}, {Key: "contrato_qa", Count: 1}}
		if err != nil || len(counts) != 1 || !slices.Equal(counts[u.project], want) {
			t.Fatalf("counts: %+v %v", counts, err)
		}
	})
}

// guestInvitation returns the ID of the invitation to ws. Multica also hides
// an invitation of a guest from a client without the capability.
func guestInvitation(t *testing.T, base, jwt, ws string) string {
	t.Helper()
	req, _ := http.NewRequest(http.MethodGet, base+"/api/invitations", nil)
	req.Header.Set("Authorization", "Bearer "+jwt)
	req.Header.Set("X-Client-Capabilities", "workspace-guests-v1")
	var list []struct {
		ID          string `json:"id"`
		WorkspaceID string `json:"workspace_id"`
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if err := json.NewDecoder(resp.Body).Decode(&list); err != nil || resp.StatusCode != http.StatusOK {
		t.Fatalf("invitations: %d %v", resp.StatusCode, err)
	}
	for _, i := range list {
		if i.WorkspaceID == ws {
			return i.ID
		}
	}
	t.Fatalf("no invitation for the guest in %d", len(list))
	return ""
}
