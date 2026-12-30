//go:build contract

// Contract test of the reads of listar_squads, listar_autopilots,
// listar_runtimes and resumen_workspace (LABSMW-217) against a real Multica:
// the fields of the allow-lists, the schedules in the list or in the detail of
// an autopilot, and the runs by day with the extra day.
// Run it with test/contract/run.sh.
package multica_test

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"os/exec"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/Mikroways/multica-mcp/internal/multica"
)

func TestContractOverview(t *testing.T) {
	base := os.Getenv("MULTICA_CONTRACT_URL")
	code := os.Getenv("MULTICA_CONTRACT_DEV_CODE")
	if base == "" || code == "" {
		t.Skip("MULTICA_CONTRACT_URL and MULTICA_CONTRACT_DEV_CODE are not set (use test/contract/run.sh)")
	}
	db := os.Getenv("MULTICA_CONTRACT_DB")
	if db == "" {
		t.Fatal("MULTICA_CONTRACT_DB is not set (use test/contract/run.sh)")
	}
	ctx := context.Background()
	c := multica.New(base, &http.Client{Timeout: 15 * time.Second}, "contract")
	u := newContractUser(t, c, base, code)
	member := joinAsMember(t, c, base, code, u)
	recent := func(at multica.Time) bool { return time.Since(at.Time).Abs() < time.Hour }

	runtimes, err := c.Runtimes(ctx, u.pat, u.ws)
	if err != nil || len(runtimes) != 1 {
		t.Fatalf("runtimes: %+v %v", runtimes, err)
	}
	var private struct {
		ID string `json:"id"`
	}
	raw(t, base, http.MethodPost, "/api/agents", u.pat, u.ws, map[string]any{
		"name": "Privado contrato", "runtime_id": runtimes[0].ID, "visibility": "private"}, &private)

	t.Run("runtimes", func(t *testing.T) {
		r := runtimes[0]
		if r.Name == "" || r.OwnerID != u.userID || r.Mode != "local" || r.Status != "online" || !recent(r.LastSeenAt) {
			t.Errorf("runtime %+v", r)
		}
	})

	t.Run("squads", func(t *testing.T) {
		var squad struct {
			ID string `json:"id"`
		}
		raw(t, base, http.MethodPost, "/api/squads", u.pat, u.ws, map[string]any{
			"name": "Squad contrato", "description": "Descripción", "leader_id": private.ID}, &squad)
		raw(t, base, http.MethodPut, "/api/squads/"+squad.ID, u.pat, u.ws, map[string]any{"instructions": "instrucciones-de-contrato"}, nil)
		var rows []map[string]any
		raw(t, base, http.MethodGet, "/api/squads", u.pat, u.ws, nil, &rows)
		if len(rows) != 1 || rows[0]["instructions"] != "instrucciones-de-contrato" {
			t.Fatalf("no instructions in the response, the test checks nothing: %v", rows)
		}
		// A member also sees the squad, with the ID of a leader that is private.
		for _, pat := range []string{u.pat, member} {
			squads, err := c.Squads(ctx, pat, u.ws)
			want := []multica.Squad{{ID: squad.ID, Name: "Squad contrato", Description: "Descripción", LeaderID: private.ID, MemberCount: 1}}
			if err != nil || !slices.Equal(squads, want) {
				t.Errorf("squads %v\n got %+v\nwant %+v", err, squads, want)
			}
		}
	})

	t.Run("autopilots", func(t *testing.T) {
		var ap struct {
			ID string `json:"id"`
		}
		raw(t, base, http.MethodPost, "/api/autopilots", u.pat, u.ws, map[string]any{"title": "Autopilot contrato",
			"description": "prompt-de-contrato", "issue_title_template": "plantilla-de-contrato",
			"assignee_type": "agent", "assignee_id": private.ID, "execution_mode": "create_issue"}, &ap)
		path := "/api/autopilots/" + ap.ID
		const zone = "America/Argentina/Buenos_Aires"
		trigger := func(in map[string]any) string {
			var out struct {
				ID string `json:"id"`
			}
			raw(t, base, http.MethodPost, path+"/triggers", u.pat, u.ws, in, &out)
			return out.ID
		}
		trigger(map[string]any{"kind": "schedule", "cron_expression": "0 9 * * 1", "timezone": zone})
		off := trigger(map[string]any{"kind": "schedule", "cron_expression": "0 3 * * *", "timezone": "UTC"})
		raw(t, base, http.MethodPatch, path+"/triggers/"+off, u.pat, u.ws, map[string]any{"enabled": false}, nil)
		trigger(map[string]any{"kind": "webhook"})

		// The person who created it gets the token of the webhook.
		var detail map[string]any
		raw(t, base, http.MethodGet, path, u.pat, u.ws, nil, &detail)
		b, _ := json.Marshal(detail["triggers"])
		if !strings.Contains(string(b), `"webhook_token":"`) {
			t.Fatal("no token of the webhook in the detail, the test checks nothing")
		}

		want := []multica.Schedule{{Cron: "0 9 * * 1", Timezone: zone}}
		read := func(pat string) multica.Autopilot {
			t.Helper()
			list, err := c.Autopilots(ctx, pat, u.ws)
			if err != nil || len(list) != 1 {
				t.Fatalf("autopilots: %d %v", len(list), err)
			}
			a := list[0]
			// Since v0.19.0 the list has the schedules.
			t.Logf("schedules in the list: %v", a.Schedules)
			if a.Schedules != nil && !slices.Equal(a.Schedules, want) {
				t.Errorf("schedules of the list: %+v", a.Schedules)
			}
			got, err := c.AutopilotSchedules(ctx, pat, u.ws, a.ID)
			if err != nil || !slices.Equal(got, want) {
				t.Errorf("schedules of the detail: %+v %v", got, err)
			}
			if a.ID != ap.ID || a.Title != "Autopilot contrato" || a.AssigneeType != "agent" || a.AssigneeID != private.ID ||
				!slices.Equal(a.TriggerKinds, []string{"schedule", "webhook"}) {
				t.Errorf("autopilot %+v", a)
			}
			if s := fmt.Sprintf("%#v", a); strings.Contains(s, "de-contrato") {
				t.Error("the client kept the prompt or the template")
			}
			return a
		}
		for _, pat := range []string{u.pat, member} {
			if a := read(pat); a.Status != "active" || !a.NextRunAt.After(time.Now()) || !a.LastRunAt.IsZero() || a.LastRunStatus != "" {
				t.Errorf("new autopilot %+v", a)
			}
		}
		raw(t, base, http.MethodPost, path+"/trigger", u.pat, u.ws, map[string]any{}, nil)
		if a := read(u.pat); !recent(a.LastRunAt) || a.LastRunStatus != "issue_created" {
			t.Errorf("after a run %+v", a)
		}
		raw(t, base, http.MethodPatch, path, u.pat, u.ws, map[string]any{"status": "paused"}, nil)
		if a := read(u.pat); a.Status != "paused" || !a.NextRunAt.IsZero() {
			t.Errorf("paused %+v", a)
		}
	})

	t.Run("runs by day, with one day more", func(t *testing.T) {
		// A zone where it is about noon: the test never goes over midnight.
		tz := "UTC"
		if noon := 12 - time.Now().UTC().Hour(); noon != 0 {
			tz = fmt.Sprintf("Etc/GMT%+d", -noon)
		}
		loc, err := time.LoadLocation(tz)
		if err != nil {
			t.Fatal(err)
		}
		// end makes a run of the private agent and sets how and when it ended.
		end := func(status, started, ended string) {
			t.Helper()
			if _, err := c.CreateIssue(ctx, u.pat, u.ws, multica.NewIssue{Title: "Ejecución " + fmt.Sprint(time.Now().UnixNano()), Status: "todo",
				AssigneeType: "agent", AssigneeID: private.ID}); err != nil {
				t.Fatal(err)
			}
			page, err := c.AgentTasks(ctx, u.pat, u.ws, private.ID, 1, "", false)
			if err != nil || len(page.Runs) != 1 {
				t.Fatalf("runs: %+v %v", page, err)
			}
			q := fmt.Sprintf("UPDATE agent_task_queue SET status = '%s', started_at = %s, completed_at = %s WHERE id = '%s'", status, started, ended, page.Runs[0].ID)
			if out, err := exec.Command("docker", "exec", db, "psql", "-U", "multica", "-d", "multica", "-v", "ON_ERROR_STOP=1", "-qAtc", q).CombinedOutput(); err != nil {
				t.Fatalf("psql: %v: %s", err, out)
			}
		}
		const now, before = "now()", "now() - interval '1 minute'"
		end("completed", before, now)
		end("failed", before, now)
		end("failed", before, now)
		end("cancelled", before, now)
		end("cancelled", "NULL", now) // it never started: it does not count
		end("completed", "now() - interval '25 hours'", "now() - interval '24 hours'")
		want := []multica.DayRuns{
			{Date: time.Now().In(loc).Format(time.DateOnly), Runs: 4, Failed: 2, Cancelled: 1},
			{Date: time.Now().In(loc).AddDate(0, 0, -1).Format(time.DateOnly), Runs: 1}}
		// The runs of a private agent are in the numbers of every member.
		for _, pat := range []string{u.pat, member} {
			rep, err := c.RunsDaily(ctx, pat, u.ws, 1, tz)
			if err != nil || rep.LimitDays != 0 || !slices.Equal(rep.Rows, want) {
				t.Errorf("report %v\n got %+v\nwant %+v", err, rep, want)
			}
		}
	})
}
