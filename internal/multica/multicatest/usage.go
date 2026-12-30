package multicatest

import (
	"net/http"
	"strconv"
	"time"
)

// Token use and activity, as in Multica v0.14.3 (dashboard.go, runtime.go):
//   - usage/daily and usage/by-hour send one day more than days;
//     usage/by-agent sends exactly days.
//   - A bad days is the default (30) and a bad tz is UTC, without an error.
//   - A runtime that the user cannot read answers 404, also if it is in the list.

// Use is the token use of one hour, for one agent and model. The rows of Runs
// are for usage/by-hour.
type Use struct {
	At                                   time.Time
	Agent, Runtime, Provider, Model      string
	Input, Output, CacheRead, CacheWrite int64
	CostTicks                            int64 // 0: the tokens have no cost
	Runs                                 int
}

type usageData struct {
	now        time.Time
	uses       []Use
	restricted map[string]bool // agent IDs
	denied     map[string]bool // runtime IDs
	limit      int
	ended      []endedRun // overview.go
}

// SetUsageClock sets the time of the windows of the usage endpoints.
func (s *Server) SetUsageClock(ws string, now time.Time) {
	s.withUsage(ws, func(u *usageData) { u.now = now })
}

// AddUse adds token use.
func (s *Server) AddUse(ws string, uses ...Use) {
	s.withUsage(ws, func(u *usageData) { u.uses = append(u.uses, uses...) })
}

// RestrictAgent puts the use of an agent in the row of the agents that the
// user cannot see.
func (s *Server) RestrictAgent(ws, agentID string) {
	s.withUsage(ws, func(u *usageData) { u.restricted[agentID] = true })
}

// DenyRuntime makes the reads of a runtime answer 404.
func (s *Server) DenyRuntime(ws, runtimeID string) {
	s.withUsage(ws, func(u *usageData) { u.denied[runtimeID] = true })
}

// SetHistoryLimit sets the days that the plan lets the dashboard read.
func (s *Server) SetHistoryLimit(ws string, days int) {
	s.withUsage(ws, func(u *usageData) { u.limit = days })
}

// SetTimezone sets the zone of a user in /api/me.
func (s *Server) SetTimezone(email, tz string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.users[email].timezone = tz
}

func (s *Server) withUsage(ws string, fn func(*usageData)) {
	s.mu.Lock()
	defer s.mu.Unlock()
	d := s.dirLocked(ws)
	if d.usage == nil {
		d.usage = &usageData{now: time.Now(), restricted: map[string]bool{}, denied: map[string]bool{}}
	}
	fn(d.usage)
}

func (s *Server) registerUsage(mux *http.ServeMux) {
	mux.HandleFunc("GET /api/dashboard/usage/daily", s.wsAuth(s.usageReport(0, func(u Use, loc *time.Location, _ map[string]bool) map[string]any {
		return map[string]any{"date": u.At.In(loc).Format("2006-01-02")}
	})))
	mux.HandleFunc("GET /api/dashboard/usage/by-agent", s.wsAuth(s.usageReport(1, func(u Use, _ *time.Location, restricted map[string]bool) map[string]any {
		if restricted[u.Agent] {
			return map[string]any{"agent_id": "__restricted_agents__"}
		}
		return map[string]any{"agent_id": u.Agent}
	})))
	mux.HandleFunc("GET /api/runtimes/{id}/usage/by-hour", s.wsAuth(s.usageByHour))
}

// since is the start of the window: days-trim days before today.
func (u *usageData) since(r *http.Request, trim, maxDays int) (time.Time, *time.Location) {
	days, err := strconv.Atoi(r.URL.Query().Get("days"))
	if err != nil || days < 1 || days > maxDays {
		days = 30
	}
	loc, err := time.LoadLocation(r.URL.Query().Get("tz"))
	if err != nil {
		loc = time.UTC
	}
	n := u.now.In(loc)
	return time.Date(n.Year(), n.Month(), n.Day()-days+trim, 0, 0, 0, 0, loc), loc
}

// window is since for the dashboard, with the limit of the plan.
func (u *usageData) window(w http.ResponseWriter, r *http.Request, trim int) (time.Time, *time.Location) {
	from, loc := u.since(r, trim, 371)
	if u.limit > 0 {
		w.Header().Set("X-Dashboard-History-Limit-Days", strconv.Itoa(u.limit))
		n := u.now.In(loc)
		if floor := time.Date(n.Year(), n.Month(), n.Day()-u.limit+1, 0, 0, 0, 0, loc); from.Before(floor) {
			from = floor
		}
	}
	return from, loc
}

// usageReport sends one row for each Use, with the fields of key: the real
// Multica adds the rows of the same key.
func (s *Server) usageReport(trim int, key func(Use, *time.Location, map[string]bool) map[string]any) func(http.ResponseWriter, *http.Request, *directory) {
	return func(w http.ResponseWriter, r *http.Request, d *directory) {
		s.mu.Lock()
		defer s.mu.Unlock()
		out := []map[string]any{}
		if u := d.usage; u != nil {
			from, loc := u.window(w, r, trim)
			for _, x := range u.uses {
				if x.At.Before(from) {
					continue
				}
				row := key(x, loc, u.restricted)
				row["provider"], row["model"], row["task_count"] = x.Provider, x.Model, x.Runs
				row["input_tokens"], row["output_tokens"] = x.Input, x.Output
				row["cache_read_tokens"], row["cache_write_tokens"] = x.CacheRead, x.CacheWrite
				row["cost_usd_ticks"] = x.CostTicks
				if x.CostTicks == 0 {
					row["uncosted_input_tokens"], row["uncosted_output_tokens"] = x.Input, x.Output
					row["uncosted_cache_read_tokens"], row["uncosted_cache_write_tokens"] = x.CacheRead, x.CacheWrite
				}
				out = append(out, row)
			}
		}
		writeJSON(w, http.StatusOK, out)
	}
}

func (s *Server) usageByHour(w http.ResponseWriter, r *http.Request, d *directory) {
	s.mu.Lock()
	defer s.mu.Unlock()
	id := r.PathValue("id")
	found := false
	for _, rt := range d.runtimes {
		found = found || rt[0] == id
	}
	if !found || (d.usage != nil && d.usage.denied[id]) {
		writeError(w, http.StatusNotFound, "runtime not found")
		return
	}
	out := []map[string]any{}
	if u := d.usage; u != nil {
		from, loc := u.since(r, 0, 365)
		for _, x := range u.uses {
			if x.Runtime == id && !x.At.Before(from) {
				out = append(out, map[string]any{"hour": x.At.In(loc).Hour(), "model": x.Model, "input_tokens": x.Input, "task_count": x.Runs})
			}
		}
	}
	writeJSON(w, http.StatusOK, out)
}
