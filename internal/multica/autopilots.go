package multica

import (
	"context"
	"net/http"
)

// Autopilots, as in Multica v0.14.3 (also v0.19.0). The structs are
// allow-lists. Multica also sends the description (it can be the prompt), the
// issue_title_template and, in the detail of an autopilot, the token, the URL,
// the path and the signing_secret_hint of a webhook: the client never reads
// them.

// ScheduleTrigger is the value of Autopilot.TriggerKinds for a schedule.
const ScheduleTrigger = "schedule"

// Autopilot is one element of GET /api/autopilots. Status is active or paused.
type Autopilot struct {
	ID           string `json:"id"`
	Title        string `json:"title"`
	AssigneeType string `json:"assignee_type"` // agent or squad
	AssigneeID   string `json:"assignee_id"`
	Status       string `json:"status"`
	// TriggerKinds are the kinds of the enabled triggers: schedule, webhook or api.
	TriggerKinds []string `json:"trigger_kinds"`
	NextRunAt    Time     `json:"next_run_at"` // zero if it is paused or has no schedule
	LastRunAt    Time     `json:"last_run_at"`
	// LastRunStatus is issue_created, running, completed, failed, skipped or
	// "" (no run).
	LastRunStatus string `json:"last_run_status"`
	// Schedules are the enabled schedules. Multica v0.14.3 does not send them:
	// use AutopilotSchedules.
	Schedules []Schedule `json:"schedules"`
}

// Schedule is a cron expression with its IANA zone.
type Schedule struct {
	Cron     string `json:"cron_expression"`
	Timezone string `json:"timezone"`
}

// Autopilots returns the autopilots of a workspace that are not archived, the
// newest first. Multica leaves out the ones of a private project that the user
// cannot see (autopilot.go:464-478).
func (c *Client) Autopilots(ctx context.Context, bearer, workspace string) ([]Autopilot, error) {
	var out struct {
		Autopilots []Autopilot `json:"autopilots"`
	}
	const route = "/api/autopilots"
	err := c.send(ctx, c.ws(http.MethodGet, route, route, bearer, workspace), nil, &out)
	return out.Autopilots, err
}

// AutopilotSchedules returns the enabled schedules of an autopilot, from its
// detail. The response has the token of a webhook for a person who can edit the
// autopilot (autopilot.go:566-600): this reads only 4 fields of each trigger.
func (c *Client) AutopilotSchedules(ctx context.Context, bearer, workspace, id string) ([]Schedule, error) {
	var out struct {
		Triggers []struct {
			Kind    string `json:"kind"`
			Enabled bool   `json:"enabled"`
			Schedule
		} `json:"triggers"`
	}
	if err := c.send(ctx, c.ws(http.MethodGet, "/api/autopilots/{id}", "/api/autopilots/"+esc(id), bearer, workspace), nil, &out); err != nil {
		return nil, err
	}
	var list []Schedule
	for _, t := range out.Triggers {
		if t.Kind != ScheduleTrigger || !t.Enabled || t.Cron == "" {
			continue
		}
		if t.Timezone == "" {
			t.Timezone = "UTC" // as the list of v0.19.0 (autopilot.sql, ListEnabledAutopilotSchedules)
		}
		list = append(list, t.Schedule)
	}
	return list, nil
}
