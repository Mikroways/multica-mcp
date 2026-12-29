//go:build contract

// Contract test of the reads of uso_runtime and actividad_runtime (LABSMW-216)
// against a real Multica: the tokens and their cost, the zone, the extra day of
// 2 of the 3 windows, the row of the private agents and a private runtime.
// Run it with test/contract/run.sh.
package multica_test

import (
	"context"
	"fmt"
	"net/http"
	"os"
	"os/exec"
	"slices"
	"testing"
	"time"

	"github.com/Mikroways/multica-mcp/internal/multica"
)

func TestContractRuntimeUsage(t *testing.T) {
	base := os.Getenv("MULTICA_CONTRACT_URL")
	code := os.Getenv("MULTICA_CONTRACT_DEV_CODE")
	if base == "" || code == "" {
		t.Skip("MULTICA_CONTRACT_URL and MULTICA_CONTRACT_DEV_CODE are not set (use test/contract/run.sh)")
	}
	db := os.Getenv("MULTICA_CONTRACT_DB")
	if db == "" {
		t.Fatal("MULTICA_CONTRACT_DB is not set (use test/contract/run.sh)")
	}
	sql := func(q string) {
		t.Helper()
		if out, err := exec.Command("docker", "exec", db, "psql", "-U", "multica", "-d", "multica", "-v", "ON_ERROR_STOP=1", "-qAtc", q).CombinedOutput(); err != nil {
			t.Fatalf("psql: %v: %s", err, out)
		}
	}
	ctx := context.Background()
	c := multica.New(base, &http.Client{Timeout: 15 * time.Second}, "contract")
	u := newContractUser(t, c, base, code)

	// A zone where it is about noon: the test never goes over midnight.
	noon := 12 - time.Now().UTC().Hour()
	tz := fmt.Sprintf("Etc/GMT%+d", -noon)
	if noon == 0 {
		tz = "UTC"
	}
	loc, err := time.LoadLocation(tz)
	if err != nil {
		t.Fatal(err)
	}
	hour := time.Now().In(loc).Hour()
	today, yesterday := time.Now().In(loc).Format(time.DateOnly), time.Now().In(loc).AddDate(0, 0, -1).Format(time.DateOnly)

	runtimes, err := c.Runtimes(ctx, u.pat, u.ws)
	if err != nil || len(runtimes) != 1 {
		t.Fatalf("runtimes: %+v %v", runtimes, err)
	}
	var private struct {
		ID string `json:"id"`
	}
	raw(t, base, http.MethodPost, "/api/agents", u.pat, u.ws, map[string]any{
		"name": "Privado contrato", "runtime_id": runtimes[0].ID, "visibility": "private"}, &private)

	// use makes a run of an agent and reports its tokens, as the daemon does.
	use := func(agent string, usage ...map[string]any) string {
		t.Helper()
		if _, err := c.CreateIssue(ctx, u.pat, u.ws, multica.NewIssue{Title: "Uso de tokens " + agent + fmt.Sprint(time.Now().UnixNano()), Status: "todo",
			AssigneeType: "agent", AssigneeID: agent}); err != nil {
			t.Fatal(err)
		}
		page, err := c.AgentTasks(ctx, u.pat, u.ws, agent, 1, "", false)
		if err != nil || len(page.Runs) != 1 {
			t.Fatalf("runs: %+v %v", page, err)
		}
		raw(t, base, http.MethodPost, "/api/daemon/tasks/"+page.Runs[0].ID+"/usage", u.jwt, "", map[string]any{"usage": usage}, nil)
		return page.Runs[0].ID
	}
	tokens := func(model string, n, ticks int64) map[string]any {
		return map[string]any{"provider": "claude", "model": model, "input_tokens": n, "output_tokens": n + 1,
			"cache_read_tokens": n + 2, "cache_write_tokens": n + 3, "cost_usd_ticks": ticks}
	}
	old := use(u.agent, tokens("opus", 1000, 0))
	sql("UPDATE task_usage SET created_at = created_at - interval '1 day' WHERE task_id = '" + old + "'")
	use(u.agent, tokens("opus", 10, 15_000_000_000), tokens("haiku", 20, 0))
	use(private.ID, tokens("opus", 100, 0))
	// The job of Multica does this every 5 minutes, up to 5 minutes ago.
	sql("SELECT rollup_task_usage_hourly_window('1970-01-01'::timestamptz, now() + interval '1 hour')")

	find := func(rep multica.UsageReport, err error, is func(multica.UsageRow) bool) multica.UsageRow {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
		i := slices.IndexFunc(rep.Rows, is)
		if i < 0 {
			t.Fatalf("no row in %+v", rep.Rows)
		}
		return rep.Rows[i]
	}
	on := func(day, model string) func(multica.UsageRow) bool {
		return func(r multica.UsageRow) bool { return r.Date == day && r.Model == model }
	}
	of := func(agent, model string) func(multica.UsageRow) bool {
		return func(r multica.UsageRow) bool { return r.AgentID == agent && r.Model == model }
	}

	t.Run("daily, with one day more", func(t *testing.T) {
		rep, err := c.UsageDaily(ctx, u.pat, u.ws, 1, tz)
		if len(rep.Rows) != 3 || rep.LimitDays != 0 {
			t.Errorf("report %+v", rep)
		}
		// The tokens of the private agent are in the total, without a cost.
		want := multica.UsageRow{Date: today, Provider: "claude", Model: "opus", InputTokens: 110, OutputTokens: 112, CacheReadTokens: 114, CacheWriteTokens: 116,
			CostTicks: 15_000_000_000, UncostedInput: 100, UncostedOutput: 101, UncostedCacheRead: 102, UncostedCacheWrite: 103}
		if got := find(rep, err, on(today, "opus")); got != want {
			t.Errorf("opus\n got %+v\nwant %+v", got, want)
		}
		if got := find(rep, err, on(today, "haiku")); got.CostTicks != 0 || got.UncostedInput != 20 {
			t.Errorf("haiku %+v", got)
		}
		if got := find(rep, err, on(yesterday, "opus")); got.InputTokens != 1000 {
			t.Errorf("yesterday %+v", got)
		}
	})

	t.Run("by agent, without the day more", func(t *testing.T) {
		rep, err := c.UsageByAgent(ctx, u.pat, u.ws, 1, tz)
		if got := find(rep, err, of(u.agent, "opus")); got.InputTokens != 10 || got.CostTicks != 15_000_000_000 || got.Date != "" {
			t.Errorf("1 day %+v", got)
		}
		rep, err = c.UsageByAgent(ctx, u.pat, u.ws, 2, tz)
		if got := find(rep, err, of(u.agent, "opus")); got.InputTokens != 1010 {
			t.Errorf("2 days %+v", got)
		}
		if got := find(rep, err, of(private.ID, "opus")); got.InputTokens != 100 {
			t.Errorf("the owner sees the private agent: %+v", got)
		}
	})

	t.Run("runs by hour, with one day more", func(t *testing.T) {
		rows, err := c.RuntimeHours(ctx, u.pat, u.ws, runtimes[0].ID, 1, tz)
		if err != nil {
			t.Fatal(err)
		}
		// 3 runs; the one with 2 models counts twice.
		n := 0
		for _, r := range rows {
			n += r.Runs
			if r.Hour != hour && r.Hour != hour+1 {
				t.Errorf("hour %d, want %d in %s", r.Hour, hour, tz)
			}
		}
		if n != 4 {
			t.Errorf("runs %d: %+v", n, rows)
		}
	})

	member := joinAsMember(t, c, base, code, u)

	t.Run("a member does not see the detail of a private agent", func(t *testing.T) {
		rep, err := c.UsageByAgent(ctx, member, u.ws, 2, tz)
		if got := find(rep, err, of(multica.RestrictedAgents, "opus")); got.InputTokens != 100 {
			t.Errorf("private agents %+v", got)
		}
		if slices.ContainsFunc(rep.Rows, func(r multica.UsageRow) bool { return r.AgentID == private.ID }) {
			t.Errorf("the member sees the private agent: %+v", rep.Rows)
		}
		if got := find(rep, err, of(u.agent, "opus")); got.InputTokens != 1010 {
			t.Errorf("agent of the workspace %+v", got)
		}
	})

	t.Run("a private runtime of another person is in the list of the owner, but not its runs", func(t *testing.T) {
		raw(t, base, http.MethodPost, "/api/daemon/register", member, "", map[string]any{
			"workspace_id": u.ws, "daemon_id": fmt.Sprintf("contract-member-%d", time.Now().UnixNano()), "device_name": "member", "cli_version": "0.14.3",
			"runtimes": []map[string]string{{"name": "Privado", "type": "claude", "version": "1.0.0", "status": "online"}}}, nil)
		list, err := c.Runtimes(ctx, u.pat, u.ws)
		if err != nil || len(list) != 2 {
			t.Fatalf("runtimes of the owner: %+v %v", list, err)
		}
		for _, r := range list {
			_, err := c.RuntimeHours(ctx, u.pat, u.ws, r.ID, 1, tz)
			if want := map[bool]int{true: 0, false: 404}[r.ID == runtimes[0].ID]; multica.StatusOf(err) != want {
				t.Errorf("%s: %v, want %d", r.Name, err, want)
			}
		}
	})

	t.Run("zone of the user", func(t *testing.T) {
		if me, err := c.Me(ctx, u.pat); err != nil || me.Timezone != "" {
			t.Fatalf("no zone: %+v %v", me, err)
		}
		raw(t, base, http.MethodPatch, "/api/me", u.jwt, "", map[string]any{"timezone": "America/Argentina/Buenos_Aires"}, nil)
		if me, err := c.Me(ctx, u.pat); err != nil || me.Timezone != "America/Argentina/Buenos_Aires" {
			t.Fatalf("zone: %+v %v", me, err)
		}
	})
}
