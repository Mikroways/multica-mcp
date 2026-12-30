package multicatest

import (
	"maps"
	"net/http"
	"time"
)

// Squads, autopilots, runtimes and the runs by day, as in Multica v0.14.3
// (squad.go, autopilot.go, runtime.go, dashboard.go).

// SetSquadJSON sets fields of a squad of GET /api/squads, for example
// description or instructions. The squad must exist (AddSquad).
func (s *Server) SetSquadJSON(ws, id string, fields map[string]any) {
	s.mu.Lock()
	defer s.mu.Unlock()
	d := s.dirLocked(ws)
	if d.squadJSON == nil {
		d.squadJSON = map[string]map[string]any{}
	}
	d.squadJSON[id] = fields
}

// SetRuntimeJSON sets fields of a runtime of GET /api/runtimes, for example
// status or owner_id. The runtime must exist (AddRuntime).
func (s *Server) SetRuntimeJSON(ws, id string, fields map[string]any) {
	s.mu.Lock()
	defer s.mu.Unlock()
	d := s.dirLocked(ws)
	if d.runtimeJSON == nil {
		d.runtimeJSON = map[string]map[string]any{}
	}
	d.runtimeJSON[id] = fields
}

// AddAutopilot adds an autopilot. row is its JSON in GET /api/autopilots: it
// needs "id". Multica v0.19.0 sends the schedules in it, and v0.14.3 does not.
// triggers are the ones of GET /api/autopilots/{id}.
func (s *Server) AddAutopilot(ws string, row map[string]any, triggers ...map[string]any) {
	s.mu.Lock()
	defer s.mu.Unlock()
	d := s.dirLocked(ws)
	d.autopilots = append(d.autopilots, autopilot{row: row, triggers: triggers})
}

type autopilot struct {
	row      map[string]any
	triggers []map[string]any
}

// AddEndedRun adds a run that ended at a time with a status: completed, failed
// or cancelled.
func (s *Server) AddEndedRun(ws string, at time.Time, status string) {
	s.withUsage(ws, func(u *usageData) { u.ended = append(u.ended, endedRun{at, status}) })
}

type endedRun struct {
	at     time.Time
	status string
}

func (s *Server) registerOverview(mux *http.ServeMux) {
	mux.HandleFunc("GET /api/autopilots", s.wsAuth(s.listAutopilots))
	mux.HandleFunc("GET /api/autopilots/{id}", s.wsAuth(s.getAutopilot))
	mux.HandleFunc("GET /api/dashboard/runtime/daily", s.wsAuth(s.runsDaily))
}

func (s *Server) listAutopilots(w http.ResponseWriter, _ *http.Request, d *directory) {
	s.mu.Lock()
	defer s.mu.Unlock()
	rows := []map[string]any{}
	for _, a := range d.autopilots {
		rows = append(rows, a.row)
	}
	writeJSON(w, http.StatusOK, map[string]any{"autopilots": rows, "total": len(rows)})
}

func (s *Server) getAutopilot(w http.ResponseWriter, r *http.Request, d *directory) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, a := range d.autopilots {
		if a.row["id"] == r.PathValue("id") {
			// The detail has no fields of the list, such as the schedules.
			row := maps.Clone(a.row)
			for _, k := range []string{"schedules", "trigger_kinds", "next_run_at", "last_run_status"} {
				delete(row, k)
			}
			writeJSON(w, http.StatusOK, map[string]any{"autopilot": row, "triggers": a.triggers, "collaborators": []any{}})
			return
		}
	}
	writeError(w, http.StatusNotFound, "autopilot not found")
}

func (s *Server) runsDaily(w http.ResponseWriter, r *http.Request, d *directory) {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := []map[string]any{}
	if u := d.usage; u != nil {
		from, loc := u.window(w, r, 0)
		rows := map[string]map[string]any{}
		for _, x := range u.ended {
			if x.at.Before(from) {
				continue
			}
			day := x.at.In(loc).Format(time.DateOnly)
			row := rows[day]
			if row == nil {
				row = map[string]any{"date": day, "total_seconds": 60, "task_count": 0, "failed_count": 0, "cancelled_count": 0}
				rows[day] = row
				out = append(out, row)
			}
			row["task_count"] = row["task_count"].(int) + 1
			if k := x.status + "_count"; row[k] != nil {
				row[k] = row[k].(int) + 1
			}
		}
	}
	writeJSON(w, http.StatusOK, out)
}
