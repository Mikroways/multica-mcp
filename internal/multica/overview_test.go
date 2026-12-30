package multica_test

import (
	"context"
	"fmt"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/Mikroways/multica-mcp/internal/multica"
)

func at(s string) multica.Time {
	v, err := time.Parse(time.RFC3339, s)
	if err != nil {
		panic(err)
	}
	return multica.Time{Time: v.UTC()}
}

// keepsNoSecret checks that a value of the client has no field of Multica that
// is not in the allow-list.
func keepsNoSecret(t *testing.T, v any) {
	t.Helper()
	if s := fmt.Sprintf("%#v", v); strings.Contains(s, "SECRET") {
		t.Errorf("the client kept a secret: %s", s)
	}
}

func TestSquadsKeepOnlyTheAllowList(t *testing.T) {
	_, c := wireServer(t, map[string]route{"GET /api/squads": {200, `[
{"id":"s-1","workspace_id":"ws-1","name":"Equipo","description":"Backend","instructions":"SECRET-INSTRUCTIONS","handoff_mode":"SECRET-MODE",
"avatar_url":"SECRET-AVATAR","leader_id":"a-1","creator_id":"SECRET-CREATOR","archived_at":null,"member_count":3,
"member_preview":[{"member_type":"agent","member_id":"SECRET-MEMBER","role":"SECRET-ROLE"}]},
{"id":"s-2","name":"Viejo","leader_id":"a-1","archived_at":"2026-12-01T00:00:00Z","member_count":1}]`}})
	got, err := c.Squads(context.Background(), "mul_x", "ws-1")
	want := []multica.Squad{{ID: "s-1", Name: "Equipo", Description: "Backend", LeaderID: "a-1", MemberCount: 3}}
	if err != nil || !reflect.DeepEqual(got, want) {
		t.Fatalf("squads %v\n got %+v\nwant %+v", err, got, want)
	}
	keepsNoSecret(t, got)
}

func TestRuntimesKeepOnlyTheAllowList(t *testing.T) {
	w, c := wireServer(t, map[string]route{"GET /api/runtimes": {200, `[
{"id":"rt-1","name":"Claude (laptop)","custom_name":"Laptop de Ana","runtime_mode":"local","status":"online","owner_id":"u-1",
"last_seen_at":"2026-12-28T22:00:00-03:00","daemon_id":"SECRET-DAEMON","device_info":"SECRET-DEVICE","launch_header":"SECRET-HEADER",
"metadata":{"k":"SECRET-METADATA"},"shared_with":["SECRET-SHARED"],"profile_id":"SECRET-PROFILE"},
{"id":"rt-2","name":"Codex","custom_name":null,"runtime_mode":"cloud","status":"offline","owner_id":null,"last_seen_at":null}]`}})
	got, err := c.Runtimes(context.Background(), "mul_x", "ws-1")
	want := []multica.Runtime{
		{ID: "rt-1", Name: "Laptop de Ana", OwnerID: "u-1", Mode: "local", Status: "online", LastSeenAt: at("2026-12-29T01:00:00Z")},
		{ID: "rt-2", Name: "Codex", Mode: "cloud", Status: "offline"}}
	if err != nil || !reflect.DeepEqual(got, want) {
		t.Fatalf("runtimes %v\n got %+v\nwant %+v", err, got, want)
	}
	keepsNoSecret(t, got)
	if w.header.Get("X-Workspace-ID") != "ws-1" {
		t.Errorf("X-Workspace-ID %q", w.header.Get("X-Workspace-ID"))
	}
}

// The list of Multica v0.14.3 has no schedules; the one of v0.19.0 has them.
func TestAutopilotsKeepOnlyTheAllowList(t *testing.T) {
	const secret = `"description":"SECRET-PROMPT","issue_title_template":"SECRET-TEMPLATE","pause_reason":"SECRET-REASON",
"created_by_id":"SECRET-CREATOR","subscribers":[{"user_id":"SECRET-USER"}],"webhook_token":"SECRET-TOKEN"`
	w, c := wireServer(t, map[string]route{"GET /api/autopilots": {200, `{"autopilots":[
{"id":"ap-1","title":"Informe","assignee_type":"squad","assignee_id":"s-1","status":"active","trigger_kinds":["schedule","webhook"],
"next_run_at":"2026-12-29T12:00:00Z","last_run_at":"2026-12-28T12:00:00Z","last_run_status":"completed",` + secret + `},
{"id":"ap-2","title":"Backup","assignee_type":"agent","assignee_id":"a-1","status":"paused","trigger_kinds":["schedule"],"last_run_at":null,
"schedules":[{"cron_expression":"0 9 * * 1","timezone":"UTC","token":"SECRET-TOKEN"}],` + secret + `}],"total":2}`}})
	got, err := c.Autopilots(context.Background(), "mul_x", "ws-1")
	want := []multica.Autopilot{
		{ID: "ap-1", Title: "Informe", AssigneeType: "squad", AssigneeID: "s-1", Status: "active", TriggerKinds: []string{"schedule", "webhook"},
			NextRunAt: at("2026-12-29T12:00:00Z"), LastRunAt: at("2026-12-28T12:00:00Z"), LastRunStatus: "completed"},
		{ID: "ap-2", Title: "Backup", AssigneeType: "agent", AssigneeID: "a-1", Status: "paused", TriggerKinds: []string{"schedule"},
			Schedules: []multica.Schedule{{Cron: "0 9 * * 1", Timezone: "UTC"}}}}
	if err != nil || !reflect.DeepEqual(got, want) {
		t.Fatalf("autopilots %v\n got %+v\nwant %+v", err, got, want)
	}
	keepsNoSecret(t, got)
	if w.header.Get("X-Workspace-ID") != "ws-1" {
		t.Errorf("X-Workspace-ID %q", w.header.Get("X-Workspace-ID"))
	}
}

// The detail has the token of the webhook for a person who can edit it: only
// the enabled schedules stay. A schedule without a zone is UTC, as in v0.19.0.
func TestAutopilotSchedules(t *testing.T) {
	_, c := wireServer(t, map[string]route{"GET /api/autopilots/ap-1": {200, `{"autopilot":{"id":"ap-1","description":"SECRET-PROMPT"},
"triggers":[
{"kind":"schedule","enabled":true,"cron_expression":"0 9 * * 1","timezone":"America/Argentina/Buenos_Aires","label":"SECRET-LABEL"},
{"kind":"schedule","enabled":true,"cron_expression":"0 18 * * 5","timezone":null},
{"kind":"schedule","enabled":false,"cron_expression":"SECRET-DISABLED","timezone":"UTC"},
{"kind":"schedule","enabled":true,"cron_expression":null,"timezone":"UTC"},
{"kind":"webhook","enabled":true,"cron_expression":"SECRET-KIND","webhook_token":"SECRET-TOKEN","webhook_path":"/SECRET-PATH","webhook_url":"https://SECRET-URL","signing_secret_hint":"SECRET-HINT"}],
"collaborators":[{"user_id":"SECRET-USER"}]}`}})
	got, err := c.AutopilotSchedules(context.Background(), "mul_x", "ws-1", "ap-1")
	want := []multica.Schedule{{Cron: "0 9 * * 1", Timezone: "America/Argentina/Buenos_Aires"}, {Cron: "0 18 * * 5", Timezone: "UTC"}}
	if err != nil || !reflect.DeepEqual(got, want) {
		t.Fatalf("schedules %v\n got %+v\nwant %+v", err, got, want)
	}
	keepsNoSecret(t, got)
	// The route of an error has no ID.
	if _, err := c.AutopilotSchedules(context.Background(), "mul_x", "ws-1", "ap-2"); multica.StatusOf(err) != 404 || strings.Contains(err.Error(), "ap-2") {
		t.Errorf("error %v", err)
	}
}

func TestRunsDaily(t *testing.T) {
	w, c := wireServer(t, map[string]route{"GET /api/dashboard/runtime/daily": {200,
		`[{"date":"2026-12-28","total_seconds":90,"task_count":7,"failed_count":2,"cancelled_count":1}]`}})
	got, err := c.RunsDaily(context.Background(), "mul_x", "ws-1", 7, "America/Argentina/Buenos_Aires")
	want := multica.RunsReport{Rows: []multica.DayRuns{{Date: "2026-12-28", Runs: 7, Failed: 2, Cancelled: 1}}}
	if err != nil || !reflect.DeepEqual(got, want) {
		t.Fatalf("report %v\n got %+v\nwant %+v", err, got, want)
	}
	if w.uri != "/api/dashboard/runtime/daily?days=7&tz=America%2FArgentina%2FBuenos_Aires" {
		t.Errorf("uri %s", w.uri)
	}
}
