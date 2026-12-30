package multica_test

import (
	"context"
	"net/http"
	"net/http/httptest"
	"net/url"
	"reflect"
	"testing"

	"github.com/Mikroways/multica-mcp/internal/multica"
)

const usageJSON = `[{"date":"2026-12-28","agent_id":"a-1","provider":"claude","model":"opus","input_tokens":1,"output_tokens":2,
"cache_read_tokens":3,"cache_write_tokens":4,"cost_usd_ticks":15000000000,"uncosted_input_tokens":5,"uncosted_output_tokens":6,
"uncosted_cache_read_tokens":7,"uncosted_cache_write_tokens":8,"task_count":9}]`

// The two reports of the dashboard: the path, the window, the zone and the
// history limit of the plan.
func TestUsageReports(t *testing.T) {
	for path, read := range map[string]func(*multica.Client) (multica.UsageReport, error){
		"/api/dashboard/usage/daily": func(c *multica.Client) (multica.UsageReport, error) {
			return c.UsageDaily(context.Background(), "mul_x", "ws-1", 7, "America/Argentina/Buenos_Aires")
		},
		"/api/dashboard/usage/by-agent": func(c *multica.Client) (multica.UsageReport, error) {
			return c.UsageByAgent(context.Background(), "mul_x", "ws-1", 7, "America/Argentina/Buenos_Aires")
		},
	} {
		for header, limit := range map[string]int{"": 0, "3": 3, "x": 0, "-1": 0} {
			var got *http.Request
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				got = r
				if header != "" {
					w.Header().Set("X-Dashboard-History-Limit-Days", header)
				}
				_, _ = w.Write([]byte(usageJSON))
			}))
			rep, err := read(multica.New(srv.URL, nil, "test"))
			srv.Close()
			if err != nil {
				t.Fatal(err)
			}
			want := multica.UsageReport{LimitDays: limit, Rows: []multica.UsageRow{{Date: "2026-12-28", AgentID: "a-1", Provider: "claude", Model: "opus",
				InputTokens: 1, OutputTokens: 2, CacheReadTokens: 3, CacheWriteTokens: 4, CostTicks: 15000000000,
				UncostedInput: 5, UncostedOutput: 6, UncostedCacheRead: 7, UncostedCacheWrite: 8}}}
			if !reflect.DeepEqual(rep, want) {
				t.Errorf("%s: report\n got %+v\nwant %+v", path, rep, want)
			}
			q := url.Values{"days": {"7"}, "tz": {"America/Argentina/Buenos_Aires"}}
			if got.Method != http.MethodGet || got.URL.Path != path || !reflect.DeepEqual(got.URL.Query(), q) || got.Header.Get("X-Workspace-ID") != "ws-1" {
				t.Errorf("%s: request %s %s", path, got.Method, got.URL)
			}
		}
	}
}

func TestRuntimeHours(t *testing.T) {
	w, c := wireServer(t, map[string]route{"GET /api/runtimes/rt-1/usage/by-hour": {200,
		`[{"hour":9,"model":"opus","input_tokens":5,"task_count":2},{"hour":9,"model":"haiku","task_count":1}]`}})
	got, err := c.RuntimeHours(context.Background(), "mul_x", "ws-1", "rt-1", 6, "UTC")
	if err != nil || !reflect.DeepEqual(got, []multica.HourRuns{{Hour: 9, Runs: 2}, {Hour: 9, Runs: 1}}) {
		t.Fatalf("hours %+v %v", got, err)
	}
	if _, uri, _, _ := w.last(); uri != "/api/runtimes/rt-1/usage/by-hour?days=6&tz=UTC" {
		t.Errorf("uri %s", uri)
	}
	// The ID goes in the path: the error does not have it.
	if _, err := c.RuntimeHours(context.Background(), "mul_x", "ws-1", "rt-x", 6, "UTC"); multica.StatusOf(err) != 404 ||
		err.Error() != "multica: GET /api/runtimes/{id}/usage/by-hour: 404" {
		t.Errorf("error %v", err)
	}
}

func TestMeTimezone(t *testing.T) {
	for body, want := range map[string]string{
		`{"id":"u-1","timezone":"America/Argentina/Buenos_Aires"}`: "America/Argentina/Buenos_Aires",
		`{"id":"u-1","timezone":null}`:                             "",
		`{"id":"u-1"}`:                                             "",
	} {
		_, c := wireServer(t, map[string]route{"GET /api/me": {200, body}})
		if u, err := c.Me(context.Background(), "mul_x"); err != nil || u.Timezone != want {
			t.Errorf("%s: %+v %v", body, u, err)
		}
	}
}
