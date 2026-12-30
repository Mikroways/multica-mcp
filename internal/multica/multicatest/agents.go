package multicatest

import (
	"maps"
	"net/http"
	"sort"
	"strconv"
	"strings"
	"time"
)

// Agents, runtimes and runs, as in Multica v0.14.3:
// GET /api/runtimes and GET /api/agents/{id}/tasks with the cursor
// "<created_at>|<id>" in X-Agent-Tasks-Next-Cursor (agent.go:3203-3340).

// RunsWithTokens is the pattern of Calls for the reads of runs that ask for
// their token use.
const RunsWithTokens = "GET /api/agents/{id}/tasks?include_usage=true"

func (s *Server) registerAgents(mux *http.ServeMux) {
	mux.HandleFunc("GET /api/runtimes", s.wsAuth(s.runtimes))
	mux.HandleFunc("GET /api/agents/{id}/tasks", s.wsAuth(s.agentTasks))
}

// SetAgentJSON adds fields to an agent of GET /api/agents (for example
// instructions or mcp_config). The agent must exist (AddAgent).
func (s *Server) SetAgentJSON(ws, id string, fields map[string]any) {
	s.mu.Lock()
	defer s.mu.Unlock()
	d := s.dirLocked(ws)
	if d.agentJSON == nil {
		d.agentJSON = map[string]map[string]any{}
	}
	d.agentJSON[id] = fields
}

// AddRuntime adds a runtime to GET /api/runtimes.
func (s *Server) AddRuntime(ws, id, name string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	d := s.dirLocked(ws)
	d.runtimes = append(d.runtimes, [2]string{id, name})
}

// AddRun adds a run of an agent. run is the JSON of Multica: it needs
// "id", "agent_id" and "created_at" (RFC 3339).
func (s *Server) AddRun(ws string, run map[string]any) {
	s.mu.Lock()
	defer s.mu.Unlock()
	d := s.dirLocked(ws)
	if d.runs == nil {
		d.runs = map[string][]map[string]any{}
	}
	agent := run["agent_id"].(string)
	d.runs[agent] = append(d.runs[agent], run)
}

// DenyRuns makes GET /api/agents/{id}/tasks answer 403 for the agent, as for
// a private agent of another user.
func (s *Server) DenyRuns(ws, agentID string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	d := s.dirLocked(ws)
	if d.deniedRuns == nil {
		d.deniedRuns = map[string]bool{}
	}
	d.deniedRuns[agentID] = true
}

func (s *Server) runtimes(w http.ResponseWriter, _ *http.Request, d *directory) {
	s.mu.Lock()
	out := []map[string]any{}
	for _, r := range d.runtimes {
		row := map[string]any{"id": r[0], "name": r[1], "custom_name": nil, "device_info": "host.local"}
		maps.Copy(row, d.runtimeJSON[r[0]])
		out = append(out, row)
	}
	s.mu.Unlock()
	writeJSON(w, http.StatusOK, out)
}

type runKey struct {
	at time.Time
	id string
}

func (k runKey) before(o runKey) bool {
	return k.at.Before(o.at) || (k.at.Equal(o.at) && k.id < o.id)
}

func keyOf(run map[string]any) runKey {
	at, _ := time.Parse(time.RFC3339Nano, run["created_at"].(string))
	return runKey{at: at, id: run["id"].(string)}
}

func (s *Server) agentTasks(w http.ResponseWriter, r *http.Request, d *directory) {
	agentID := r.PathValue("id")
	s.mu.Lock()
	defer s.mu.Unlock()
	found := false
	for _, a := range d.agents {
		found = found || a[0] == agentID
	}
	if !found {
		writeError(w, http.StatusNotFound, "agent not found")
		return
	}
	if d.deniedRuns[agentID] {
		writeError(w, http.StatusForbidden, "you do not have access to this agent")
		return
	}
	if r.URL.Query().Get("include_usage") == "true" {
		s.calls[RunsWithTokens]++
	}
	limit := 200
	if v := r.URL.Query().Get("limit"); v != "" {
		n, err := strconv.Atoi(v)
		if err != nil || n < 1 {
			writeError(w, http.StatusBadRequest, "limit must be a positive integer")
			return
		}
		limit = min(n, 200)
	}
	var cursor *runKey
	if v := r.URL.Query().Get("before"); v != "" {
		ts, id, ok := strings.Cut(v, "|")
		at, err := time.Parse(time.RFC3339Nano, ts)
		if !ok || err != nil || id == "" {
			writeError(w, http.StatusBadRequest, "invalid before cursor")
			return
		}
		cursor = &runKey{at: at, id: id}
	}
	type keyed struct {
		key runKey
		run map[string]any
	}
	var list []keyed
	for _, run := range d.runs[agentID] {
		if k := keyOf(run); cursor == nil || k.before(*cursor) {
			list = append(list, keyed{k, run})
		}
	}
	sort.Slice(list, func(i, j int) bool { return list[j].key.before(list[i].key) })
	if len(list) > limit {
		list = list[:limit]
		last := list[limit-1].key
		w.Header().Set("X-Agent-Tasks-Next-Cursor", last.at.UTC().Format(time.RFC3339Nano)+"|"+last.id)
	}
	runs := []map[string]any{}
	for _, k := range list {
		runs = append(runs, k.run)
	}
	writeJSON(w, http.StatusOK, runs)
}
