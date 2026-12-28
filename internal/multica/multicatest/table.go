package multicatest

import (
	"bytes"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"slices"
	"sort"
	"time"
)

// The issue table of Multica v0.14.3, as the contract test checks it
// (server/internal/handler/issue_table_*.go): the scope is the workspace,
// the filters are statuses, assignees, project_ids and one date field, the
// order is updated_at desc, or created_at desc. Unknown fields are a 400, like Multica.

type tableActor struct {
	Type string `json:"type"`
	ID   string `json:"id"`
}

type tableQuery struct {
	Scope struct {
		Kind string `json:"kind"`
	} `json:"scope"`
	Filters struct {
		Statuses   []string     `json:"statuses"`
		Assignees  []tableActor `json:"assignees"`
		ProjectIDs []string     `json:"project_ids"`
		Date       *struct {
			Field string `json:"field"`
			Start string `json:"start"`
			End   string `json:"end"`
		} `json:"date"`
	} `json:"filters"`
	Sort struct {
		Field     string `json:"field"`
		Direction string `json:"direction"`
	} `json:"sort"`
}

// Status is a status of the workspace catalog. Behavior is the seven-value
// category of v0.14.3 (todo, in_progress, ...).
type Status struct{ Key, Name, Behavior string }

var builtInStatuses = []Status{
	{"backlog", "Backlog", "backlog"}, {"todo", "Todo", "todo"}, {"in_progress", "In Progress", "in_progress"},
	{"in_review", "In Review", "in_review"}, {"blocked", "Blocked", "blocked"}, {"done", "Done", "done"},
	{"cancelled", "Cancelled", "cancelled"},
}

// AddStatus adds a custom status to the catalog of a workspace.
func (s *Server) AddStatus(ws string, st Status) {
	s.mu.Lock()
	defer s.mu.Unlock()
	d := s.dirLocked(ws)
	d.statuses = append(d.statuses, st)
}

// TableQueries returns the "query" of every table request, in order.
func (s *Server) TableQueries() []json.RawMessage {
	s.mu.Lock()
	defer s.mu.Unlock()
	return slices.Clone(s.tableQueries)
}

func (s *Server) registerTable(mux *http.ServeMux) {
	mux.HandleFunc("POST /api/issues/table/rows", s.wsAuth(s.tableRows))
	mux.HandleFunc("POST /api/issues/table/facets", s.wsAuth(s.tableFacets))
	mux.HandleFunc("POST /api/issues/table/groups", s.wsAuth(s.tableGroups))
	mux.HandleFunc("GET /api/issue-statuses", s.wsAuth(s.issueStatuses))
}

func (s *Server) issueStatuses(w http.ResponseWriter, r *http.Request, d *directory) {
	s.mu.Lock()
	all := slices.Concat(builtInStatuses, d.statuses)
	s.mu.Unlock()
	out := make([]map[string]any, 0, len(all))
	for _, st := range all {
		out = append(out, map[string]any{"id": "status-" + st.Key, "key": st.Key, "name": st.Name,
			"category": st.Behavior, "description": "", "archived_at": nil})
	}
	writeJSON(w, http.StatusOK, map[string]any{"statuses": out, "total": len(out)})
}

// decodeStrict decodes one JSON object without unknown fields.
func decodeStrict(r *http.Request, dst any) error {
	b, err := io.ReadAll(io.LimitReader(r.Body, 1<<20))
	if err != nil {
		return err
	}
	dec := json.NewDecoder(bytes.NewReader(b))
	dec.DisallowUnknownFields()
	if err := dec.Decode(dst); err != nil {
		return err
	}
	if dec.More() {
		return errors.New("more than one object")
	}
	return nil
}

// matchLocked returns the issues of q, the most recently updated first, and
// the fingerprint of q. ok is false after a 400.
func (s *Server) matchLocked(w http.ResponseWriter, d *directory, raw json.RawMessage) ([]*Issue, string, bool) {
	var q tableQuery
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&q); err != nil {
		writeError(w, http.StatusBadRequest, "invalid issue table query")
		return nil, "", false
	}
	if q.Scope.Kind != "workspace" {
		writeError(w, http.StatusBadRequest, "invalid scope.kind")
		return nil, "", false
	}
	var start, end time.Time
	field := ""
	if q.Filters.Date != nil {
		field = q.Filters.Date.Field
		var e1, e2 error
		start, e1 = time.Parse(time.RFC3339Nano, q.Filters.Date.Start)
		end, e2 = time.Parse(time.RFC3339Nano, q.Filters.Date.End)
		if (field != "created_at" && field != "updated_at") || e1 != nil || e2 != nil || !start.Before(end) {
			writeError(w, http.StatusBadRequest, "invalid filters.date range")
			return nil, "", false
		}
	}
	var out []*Issue
	for _, is := range d.issues {
		if len(q.Filters.Statuses) > 0 && !slices.Contains(q.Filters.Statuses, is.Status) {
			continue
		}
		if len(q.Filters.Assignees) > 0 && !slices.Contains(q.Filters.Assignees, tableActor{is.AssigneeType, is.AssigneeID}) {
			continue
		}
		if len(q.Filters.ProjectIDs) > 0 && !slices.Contains(q.Filters.ProjectIDs, is.ProjectID) {
			continue
		}
		if field != "" {
			at := is.UpdatedAt
			if field == "created_at" {
				at = is.CreatedAt
			}
			if at.Before(start) || !at.Before(end) {
				continue
			}
		}
		out = append(out, is)
	}
	sort.SliceStable(out, func(i, j int) bool {
		a, b := out[i], out[j]
		if q.Sort.Field != "created_at" && !a.UpdatedAt.Equal(b.UpdatedAt) {
			return a.UpdatedAt.After(b.UpdatedAt)
		}
		if !a.CreatedAt.Equal(b.CreatedAt) {
			return a.CreatedAt.After(b.CreatedAt)
		}
		return a.ID > b.ID
	})
	sum := sha256.Sum256(raw)
	return out, hex.EncodeToString(sum[:8]), true
}

type fakeCursor struct {
	Query  string `json:"query"`
	Offset int    `json:"offset"`
}

func (s *Server) tableRows(w http.ResponseWriter, r *http.Request, d *directory) {
	var req struct {
		Query json.RawMessage `json:"query"`
		Group struct {
			Kind string `json:"kind"`
		} `json:"group"`
		GroupKey  *string `json:"group_key"`
		Hierarchy struct {
			Enabled bool `json:"enabled"`
		} `json:"hierarchy"`
		ParentID *string `json:"parent_id"`
		Page     struct {
			Limit  int     `json:"limit"`
			Cursor *string `json:"cursor"`
		} `json:"page"`
	}
	if err := decodeStrict(r, &req); err != nil || req.Group.Kind != "none" || req.Hierarchy.Enabled {
		writeError(w, http.StatusBadRequest, "invalid issue table query")
		return
	}
	limit := req.Page.Limit
	if limit == 0 {
		limit = 50
	}
	if limit < 1 || limit > 100 {
		writeError(w, http.StatusBadRequest, "page.limit must be between 1 and 100")
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.tableQueries = append(s.tableQueries, req.Query)
	match, fp, ok := s.matchLocked(w, d, req.Query)
	if !ok {
		return
	}
	offset, first := 0, true
	if req.Page.Cursor != nil && *req.Page.Cursor != "" {
		first = false
		var c fakeCursor
		b, err := base64.RawURLEncoding.DecodeString(*req.Page.Cursor)
		if err != nil || json.Unmarshal(b, &c) != nil {
			writeError(w, http.StatusBadRequest, "invalid cursor")
			return
		}
		if c.Query != fp {
			writeJSON(w, http.StatusConflict, map[string]any{"error": "cursor_query_mismatch"})
			return
		}
		offset = c.Offset
	}
	total := 0
	if first {
		total = len(match) // only the first page has the total
	}
	page := match[min(offset, len(match)):]
	var next any
	if len(page) > limit {
		page = page[:limit]
		b, _ := json.Marshal(fakeCursor{Query: fp, Offset: offset + limit})
		next = base64.RawURLEncoding.EncodeToString(b)
	}
	rows := make([]map[string]any, 0, len(page))
	for _, is := range page {
		m := issueJSON(is)
		m["status_name"] = statusNameLocked(d, is.Status)
		m["metadata"] = map[string]any{}
		rows = append(rows, map[string]any{"issue": m, "direct_child_count": 0})
	}
	writeJSON(w, http.StatusOK, map[string]any{"query_fingerprint": fp, "group_key": nil, "parent_id": nil,
		"total": total, "rows": rows, "branch_total": len(rows), "next_cursor": next})
}

func (s *Server) tableFacets(w http.ResponseWriter, r *http.Request, d *directory) {
	var req struct {
		Query  json.RawMessage `json:"query"`
		Facets []struct {
			Kind string `json:"kind"`
		} `json:"facets"`
		IncludeTotal *bool `json:"include_total"`
	}
	if err := decodeStrict(r, &req); err != nil || len(req.Facets) == 0 {
		writeError(w, http.StatusBadRequest, "invalid issue table query")
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.tableQueries = append(s.tableQueries, req.Query)
	match, fp, ok := s.matchLocked(w, d, req.Query)
	if !ok {
		return
	}
	facets := make([]map[string]any, 0, len(req.Facets))
	for _, f := range req.Facets {
		counts := map[string]int{}
		for _, is := range match {
			switch f.Kind {
			case "status":
				counts[is.Status]++
			case "assignee":
				if is.AssigneeType == "" {
					counts["__none__"]++
				} else {
					counts[is.AssigneeType+":"+is.AssigneeID]++
				}
			case "creator":
				counts[is.CreatorType+":"+is.CreatorID]++
			case "project":
				if is.ProjectID == "" {
					counts["__none__"]++
				} else {
					counts[is.ProjectID]++
				}
			default:
				writeError(w, http.StatusBadRequest, "invalid facets.kind")
				return
			}
		}
		keys := make([]string, 0, len(counts))
		for k := range counts {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		values := make([]map[string]any, 0, len(keys))
		for _, k := range keys {
			values = append(values, map[string]any{"key": k, "count": counts[k]})
		}
		facets = append(facets, map[string]any{"kind": f.Kind, "values": values})
	}
	total := 0
	if req.IncludeTotal == nil || *req.IncludeTotal {
		total = len(match)
	}
	writeJSON(w, http.StatusOK, map[string]any{"query_fingerprint": fp, "total": total, "facets": facets})
}

// tableGroups is the compound group "project" and "status" of Multica
// v0.14.3 (issue_table_group.go): one group per project with issues (here in
// the order of the key), with all the statuses, also with a count of 0.
func (s *Server) tableGroups(w http.ResponseWriter, r *http.Request, d *directory) {
	var req struct {
		Query json.RawMessage `json:"query"`
		Group struct {
			Kind      string `json:"kind"`
			Primary   string `json:"primary"`
			Secondary string `json:"secondary"`
		} `json:"group"`
		Page struct {
			Limit int `json:"limit"`
		} `json:"page"`
	}
	if err := decodeStrict(r, &req); err != nil || req.Page.Limit < 1 || req.Page.Limit > 100 {
		writeError(w, http.StatusBadRequest, "invalid issue table query")
		return
	}
	if req.Group.Kind != "compound" || req.Group.Primary != "project" || req.Group.Secondary != "status" {
		writeError(w, http.StatusUnprocessableEntity, "unsupported_group")
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.tableQueries = append(s.tableQueries, req.Query)
	match, fp, ok := s.matchLocked(w, d, req.Query)
	if !ok {
		return
	}
	counts := map[string]map[string]int{}
	for _, is := range match {
		if counts[is.ProjectID] == nil {
			counts[is.ProjectID] = map[string]int{}
		}
		counts[is.ProjectID][is.Status]++
	}
	groups := []map[string]any{}
	for id, byStatus := range counts {
		value, key, count := map[string]any{"kind": "project", "actor": nil}, "project:none", 0
		if id != "" {
			key, value["project_id"] = "project:"+id, id
		}
		cells := []map[string]any{}
		for _, st := range slices.Concat(builtInStatuses, d.statuses) {
			count += byStatus[st.Key]
			cells = append(cells, map[string]any{"key": "compound:" + key + ":status:" + st.Key, "count": byStatus[st.Key],
				"value": map[string]any{"kind": "status", "status": st.Key, "actor": nil}})
		}
		groups = append(groups, map[string]any{"key": key, "value": value, "count": count, "secondary_groups": cells})
	}
	sort.Slice(groups, func(i, j int) bool { return groups[i]["key"].(string) < groups[j]["key"].(string) })
	var next any
	if len(groups) > req.Page.Limit {
		groups, next = groups[:req.Page.Limit], "next"
	}
	writeJSON(w, http.StatusOK, map[string]any{"query_fingerprint": fp, "total": len(match), "groups": groups, "next_cursor": next})
}

// statusNameLocked returns the catalog name of a custom status, or the key.
func statusNameLocked(d *directory, key string) string {
	for _, st := range d.statuses {
		if st.Key == key {
			return st.Name
		}
	}
	return key
}
