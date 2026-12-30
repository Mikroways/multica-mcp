package multica

import (
	"context"
	"net/http"
	"net/url"
	"strconv"
)

// Token use and activity, as in Multica v0.14.3 (also v0.16.1). Multica takes
// a bad days or tz without an error and uses its default: the caller checks
// them first.

// UsageRow is the token use of one model: of a day (UsageDaily) or of an agent
// (UsageByAgent). CostTicks is the price of the provider in 1e-10 USD, for the
// tokens that have one. The Uncosted fields are the tokens without a price.
type UsageRow struct {
	Date               string `json:"date"` // 2026-12-28, in the zone of the query
	AgentID            string `json:"agent_id"`
	Provider           string `json:"provider"`
	Model              string `json:"model"`
	InputTokens        int64  `json:"input_tokens"`
	OutputTokens       int64  `json:"output_tokens"`
	CacheReadTokens    int64  `json:"cache_read_tokens"`
	CacheWriteTokens   int64  `json:"cache_write_tokens"`
	CostTicks          int64  `json:"cost_usd_ticks"`
	UncostedInput      int64  `json:"uncosted_input_tokens"`
	UncostedOutput     int64  `json:"uncosted_output_tokens"`
	UncostedCacheRead  int64  `json:"uncosted_cache_read_tokens"`
	UncostedCacheWrite int64  `json:"uncosted_cache_write_tokens"`
}

// UsageReport is a report of the dashboard. LimitDays is the number of days
// that the plan of the workspace lets the dashboard read, or 0 without a limit
// (dashboard_history.go).
type UsageReport struct {
	Rows      []UsageRow
	LimitDays int
}

// RestrictedAgents is the agent ID of the row of all the agents that the user
// cannot see (dashboard.go:50-54). For an owner or admin too, it has the hidden
// agents of Multica (agent_access.go:387-413).
const RestrictedAgents = "__restricted_agents__"

const historyLimitHeader = "X-Dashboard-History-Limit-Days"

// UsageDaily returns the token use of a workspace by day and model, the most
// recent day first. Multica sends one day more than days: today and the days
// before it (dashboard.go, "Cutoff convention"). days is 1 to 371.
func (c *Client) UsageDaily(ctx context.Context, bearer, workspace string, days int, tz string) (UsageReport, error) {
	return c.usage(ctx, "/api/dashboard/usage/daily", bearer, workspace, days, tz)
}

// UsageByAgent returns the token use by agent and model, without a day. The
// window is exactly days, with today.
func (c *Client) UsageByAgent(ctx context.Context, bearer, workspace string, days int, tz string) (UsageReport, error) {
	return c.usage(ctx, "/api/dashboard/usage/by-agent", bearer, workspace, days, tz)
}

func (c *Client) usage(ctx context.Context, route, bearer, workspace string, days int, tz string) (UsageReport, error) {
	var rep UsageReport
	var err error
	if rep.LimitDays, err = c.report(ctx, route, bearer, workspace, days, tz, &rep.Rows); err != nil {
		return UsageReport{}, err
	}
	return rep, nil
}

// report reads the rows of a report of the dashboard. limit is the LimitDays
// of the report.
func (c *Client) report(ctx context.Context, route, bearer, workspace string, days int, tz string, rows any) (limit int, err error) {
	var header string
	cl := c.ws(http.MethodGet, route, route+"?"+windowQuery(days, tz), bearer, workspace)
	cl.header, cl.headerOut = historyLimitHeader, &header
	if err := c.send(ctx, cl, nil, rows); err != nil {
		return 0, err
	}
	if n, err := strconv.Atoi(header); err == nil && n > 0 {
		return n, nil
	}
	return 0, nil
}

// DayRuns is the number of runs that ended on a day: Runs has the completed,
// the failed and the cancelled ones.
type DayRuns struct {
	Date      string `json:"date"` // 2026-12-28, in the zone of the query
	Runs      int    `json:"task_count"`
	Failed    int    `json:"failed_count"`
	Cancelled int    `json:"cancelled_count"`
}

// RunsReport is the report of RunsDaily. LimitDays is as in UsageReport.
type RunsReport struct {
	Rows      []DayRuns
	LimitDays int
}

// RunsDaily returns the runs of a workspace by the day of their end. It counts
// only the runs that started and ended, of all the agents, also the ones that
// the user cannot see (task_usage.sql, ListDashboardRunTimeDaily). Multica
// sends one day more than days, as in UsageDaily. days is 1 to 371.
func (c *Client) RunsDaily(ctx context.Context, bearer, workspace string, days int, tz string) (RunsReport, error) {
	var rep RunsReport
	var err error
	if rep.LimitDays, err = c.report(ctx, "/api/dashboard/runtime/daily", bearer, workspace, days, tz, &rep.Rows); err != nil {
		return RunsReport{}, err
	}
	return rep, nil
}

func windowQuery(days int, tz string) string {
	return url.Values{"days": {strconv.Itoa(days)}, "tz": {tz}}.Encode()
}

// HourRuns is the number of runs of one model in an hour of the day (0 to 23).
type HourRuns struct {
	Hour int `json:"hour"`
	Runs int `json:"task_count"`
}

// RuntimeHours returns the runs of a runtime by hour of the day and model
// (runtime_usage.sql, GetRuntimeUsageByHour). It counts the runs that reported
// tokens, in the hour of their first report: a run with 2 models is in 2 rows.
// The window has one day more than days, and the rows have no day to remove it.
// days is 1 to 365. A runtime that the user cannot read answers 404: for an
// owner or admin, GET /api/runtimes also has the private ones of other people.
func (c *Client) RuntimeHours(ctx context.Context, bearer, workspace, runtimeID string, days int, tz string) ([]HourRuns, error) {
	var out []HourRuns
	err := c.send(ctx, c.ws(http.MethodGet, "/api/runtimes/{id}/usage/by-hour",
		"/api/runtimes/"+esc(runtimeID)+"/usage/by-hour?"+windowQuery(days, tz), bearer, workspace), nil, &out)
	return out, err
}
