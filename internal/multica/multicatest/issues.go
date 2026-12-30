package multicatest

import (
	"cmp"
	"encoding/json"
	"fmt"
	"maps"
	"net/http"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
)

// Issue is an issue of the fake server. A zero CreatedAt is one minute after
// the issue before; a zero UpdatedAt is CreatedAt.
type Issue struct {
	ID, Identifier, Title, Description, Status, Priority string
	AssigneeType, AssigneeID, ProjectID                  string
	CreatorType, CreatorID                               string
	CreatedAt, UpdatedAt                                 time.Time
}

// issueEpoch is the CreatedAt of the first issue of a workspace without a time.
var issueEpoch = time.Date(2026, 12, 1, 9, 0, 0, 0, time.UTC)

// Comment is a comment of the fake server. A zero CreatedAt is one minute
// after the comment before. Deleted is a tombstone: a deleted comment that
// keeps its replies (its content is empty). An empty Type is "comment", as in
// Multica.
type Comment struct {
	ID, IssueID, AuthorType, AuthorID, Content, ParentID string
	CreatedAt                                            time.Time
	Deleted                                              bool
	Type                                                 string // comment, progress_update, status_change or system
}

// Task is an agent task of the fake server.
type Task struct {
	ID, AgentID, IssueID, Status string
	StartedAt, CompletedAt       time.Time
}

// Run is a run that a write started.
type Run struct {
	IssueID, AgentID, Source string
}

type directory struct {
	members  [][2]string // user_id, name
	agents   [][2]string // id, name
	squads   [][3]string // id, name, leader_id
	projects [][2]string // id, title
	issues   []*Issue
	comments []*Comment
	tasks    []Task
	progress map[string][2]int // parent issue id -> total, done
	working  []map[string]any
	handoff  map[string]string // project id -> agent id of the start step
	statuses []Status          // custom statuses

	backlogRuns bool // backlog does not park the agents

	memberJSON  map[string]map[string]any // user id -> fields of GET /api/workspaces/{id}/members
	projectJSON map[string]map[string]any // project id -> extra fields of GET /api/projects

	// Agents and runs (agents.go).
	agentJSON  map[string]map[string]any   // agent id -> extra fields of GET /api/agents
	runtimes   [][2]string                 // id, name
	runs       map[string][]map[string]any // agent id -> runs
	deniedRuns map[string]bool             // agent id -> GET /api/agents/{id}/tasks answers 403
	usage      *usageData                  // token use (usage.go)

	// overview.go
	squadJSON   map[string]map[string]any // squad id -> extra fields of GET /api/squads
	runtimeJSON map[string]map[string]any // runtime id -> extra fields of GET /api/runtimes
	autopilots  []autopilot
}

func (s *Server) dirLocked(ws string) *directory {
	if s.dirs == nil {
		s.dirs = map[string]*directory{}
	}
	d := s.dirs[ws]
	if d == nil {
		d = &directory{progress: map[string][2]int{}}
		s.dirs[ws] = d
	}
	return d
}

// MemberEmail is the email of a member in GET /api/workspaces/{id}/members.
// No tool gives it.
func MemberEmail(userID string) string { return userID + "@members.example.com" }

// AddMember adds a member to a workspace. userID is the assignee ID.
func (s *Server) AddMember(ws, userID, name string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	d := s.dirLocked(ws)
	d.members = append(d.members, [2]string{userID, name})
}

// SetMemberJSON sets fields of a member, for example role or created_at.
// Multica hides a member with the role "guest" from a client without the
// capability workspace-guests-v1 (workspace.go:685-695 in v0.14.3).
func (s *Server) SetMemberJSON(ws, userID string, fields map[string]any) {
	s.mu.Lock()
	defer s.mu.Unlock()
	d := s.dirLocked(ws)
	if d.memberJSON == nil {
		d.memberJSON = map[string]map[string]any{}
	}
	d.memberJSON[userID] = fields
}

// SetProjectJSON sets fields of a project, for example status.
func (s *Server) SetProjectJSON(ws, id string, fields map[string]any) {
	s.mu.Lock()
	defer s.mu.Unlock()
	d := s.dirLocked(ws)
	if d.projectJSON == nil {
		d.projectJSON = map[string]map[string]any{}
	}
	d.projectJSON[id] = fields
}

// AddAgent adds an agent to a workspace.
func (s *Server) AddAgent(ws, id, name string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	d := s.dirLocked(ws)
	d.agents = append(d.agents, [2]string{id, name})
}

// AddSquad adds a squad with its leader agent.
func (s *Server) AddSquad(ws, id, name, leaderID string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	d := s.dirLocked(ws)
	d.squads = append(d.squads, [3]string{id, name, leaderID})
}

// AddProject adds a project to a workspace.
func (s *Server) AddProject(ws, id, title string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	d := s.dirLocked(ws)
	d.projects = append(d.projects, [2]string{id, title})
}

// SetBacklogParks sets whether backlog parks the agents: a new or assigned
// issue in backlog starts no agent. The default is true, as in Multica before
// v0.17.0 and in the workspaces that existed then. A workspace that Multica
// v0.17.0 or later creates does not park (parks_agent = false).
func (s *Server) SetBacklogParks(ws string, parks bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.dirLocked(ws).backlogRuns = !parks
}

// parked reports whether an issue in status starts no agent when it is
// created or assigned.
func (d *directory) parked(status string) bool { return status == "backlog" && !d.backlogRuns }

// SetProjectHandoff makes the workflow of a project hand a new issue without
// assignee to an agent, in a status that does not park the agents (Multica
// issue.go CreateIssue).
func (s *Server) SetProjectHandoff(ws, projectID, agentID string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	d := s.dirLocked(ws)
	if d.handoff == nil {
		d.handoff = map[string]string{}
	}
	d.handoff[projectID] = agentID
}

// handoffLocked applies the workflow handoff of a new issue.
func (s *Server) handoffLocked(d *directory, assigneeType, assigneeID, projectID, status string) (string, string) {
	if assigneeType == "" && !d.parked(status) {
		if a, ok := d.handoff[projectID]; ok && projectID != "" {
			return "agent", a
		}
	}
	return assigneeType, assigneeID
}

// AddIssue adds an issue. Empty ID, Identifier and Status get values.
func (s *Server) AddIssue(ws string, is Issue) Issue {
	s.mu.Lock()
	defer s.mu.Unlock()
	return *s.addIssueLocked(ws, is)
}

func (s *Server) addIssueLocked(ws string, is Issue) *Issue {
	d := s.dirLocked(ws)
	if is.ID == "" {
		is.ID = fmt.Sprintf("00000000-0000-4000-8000-%012d", len(d.issues)+1+len(s.dirs)*1000)
	}
	if is.Identifier == "" {
		is.Identifier = fmt.Sprintf("%s-%d", s.prefixLocked(ws), len(d.issues)+1)
	}
	if is.Status == "" {
		is.Status = "todo"
	}
	if is.CreatedAt.IsZero() {
		is.CreatedAt = issueEpoch.Add(time.Duration(len(d.issues)) * time.Minute)
	}
	if is.UpdatedAt.IsZero() {
		is.UpdatedAt = is.CreatedAt
	}
	p := &is
	d.issues = append(d.issues, p)
	return p
}

// AddComment adds a comment to an issue.
func (s *Server) AddComment(ws string, c Comment) {
	s.mu.Lock()
	defer s.mu.Unlock()
	d := s.dirLocked(ws)
	if c.ID == "" {
		c.ID = fmt.Sprintf("comment-%03d", len(d.comments)+1)
	}
	if c.CreatedAt.IsZero() {
		c.CreatedAt = issueEpoch.Add(time.Hour + time.Duration(len(d.comments))*time.Minute)
	}
	d.comments = append(d.comments, &c)
}

// AddTask adds an agent task.
func (s *Server) AddTask(ws string, t Task) {
	s.mu.Lock()
	defer s.mu.Unlock()
	d := s.dirLocked(ws)
	d.tasks = append(d.tasks, t)
}

// SetProgress sets the sub-issue progress of a parent issue.
func (s *Server) SetProgress(ws, parentID string, total, done int) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.dirLocked(ws).progress[parentID] = [2]int{total, done}
}

// AddWorkingAgent adds an element to GET /api/working-agents.
func (s *Server) AddWorkingAgent(ws, id, name string, running int, issueIDs ...string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	d := s.dirLocked(ws)
	d.working = append(d.working, map[string]any{"id": id, "name": name, "running_task_count": running, "issue_ids": issueIDs})
}

// SetPreviewBlind makes both previews return no agents. The writes still
// start runs: it simulates a preview that misses an agent.
func (s *Server) SetPreviewBlind(b bool) { s.mu.Lock(); s.blind = b; s.mu.Unlock() }

// Started returns the runs that writes started, in order.
func (s *Server) Started() []Run {
	s.mu.Lock()
	defer s.mu.Unlock()
	return slices.Clone(s.started)
}

// Issues returns the issues of a workspace.
func (s *Server) Issues(ws string) []Issue {
	s.mu.Lock()
	defer s.mu.Unlock()
	var out []Issue
	for _, is := range s.dirLocked(ws).issues {
		out = append(out, *is)
	}
	return out
}

// Comments returns the comments of a workspace.
func (s *Server) Comments(ws string) []Comment {
	s.mu.Lock()
	defer s.mu.Unlock()
	var out []Comment
	for _, c := range s.dirLocked(ws).comments {
		out = append(out, *c)
	}
	return out
}

// IdempotencyKeys returns the Idempotency-Key of every comment request.
func (s *Server) IdempotencyKeys() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return slices.Clone(s.idemKeys)
}

func (s *Server) prefixLocked(ws string) string {
	for _, u := range s.users {
		for _, w := range u.workspaces {
			if w.ID == ws {
				return w.IssuePrefix
			}
		}
	}
	return "X"
}

func (s *Server) registerIssues(mux *http.ServeMux) {
	mux.HandleFunc("GET /api/issues", s.wsAuth(s.listIssues))
	mux.HandleFunc("POST /api/issues", s.wsAuth(s.createIssue))
	mux.HandleFunc("GET /api/issues/search", s.wsAuth(s.searchIssues))
	mux.HandleFunc("GET /api/issues/child-progress", s.wsAuth(s.childProgress))
	mux.HandleFunc("POST /api/issues/preview-trigger", s.wsAuth(s.previewTrigger))
	mux.HandleFunc("GET /api/issues/{id}", s.wsAuth(s.getIssue))
	mux.HandleFunc("PUT /api/issues/{id}", s.wsAuth(s.updateIssue))
	mux.HandleFunc("GET /api/issues/{id}/comments", s.wsAuth(s.listComments))
	mux.HandleFunc("POST /api/issues/{id}/comments", s.wsAuth(s.addComment))
	mux.HandleFunc("POST /api/issues/{id}/comments/trigger-preview", s.wsAuth(s.previewComment))
	mux.HandleFunc("GET /api/issues/{id}/active-task", s.wsAuth(s.activeTask))
	mux.HandleFunc("GET /api/issues/{id}/task-runs", s.wsAuth(s.taskRuns))
	mux.HandleFunc("GET /api/working-agents", s.wsAuth(s.workingAgents))
	mux.HandleFunc("GET /api/workspaces/{wsid}/members", s.auth(s.members))
	mux.HandleFunc("GET /api/agents", s.wsAuth(s.agents))
	mux.HandleFunc("GET /api/squads", s.wsAuth(s.squads))
	mux.HandleFunc("GET /api/projects", s.wsAuth(s.projects))
	s.registerTable(mux)
}

func memberOf(u *user, ws string) bool {
	for _, w := range u.workspaces {
		if w.ID == ws {
			return true
		}
	}
	return false
}

// wsAuth is auth plus the workspace header, like RequireWorkspaceMember.
func (s *Server) wsAuth(next func(http.ResponseWriter, *http.Request, *directory)) http.HandlerFunc {
	return s.auth(func(w http.ResponseWriter, r *http.Request, u *user, _ string) {
		ws := r.Header.Get("X-Workspace-ID")
		if ws == "" {
			writeError(w, http.StatusBadRequest, "workspace_id or workspace_slug is required")
			return
		}
		s.mu.Lock()
		ok := memberOf(u, ws)
		s.mu.Unlock()
		if !ok {
			writeError(w, http.StatusNotFound, "workspace not found")
			return
		}
		s.mu.Lock()
		d := s.dirLocked(ws)
		s.mu.Unlock()
		next(w, r, d)
	})
}

func issueJSON(is *Issue) map[string]any {
	var assigneeType, assigneeID, projectID any
	if is.AssigneeType != "" {
		assigneeType, assigneeID = is.AssigneeType, is.AssigneeID
	}
	if is.ProjectID != "" {
		projectID = is.ProjectID
	}
	return map[string]any{
		"id": is.ID, "identifier": is.Identifier, "title": is.Title, "description": is.Description,
		"status": is.Status, "status_name": is.Status, "status_category": is.Status, "priority": is.Priority,
		"assignee_type": assigneeType, "assignee_id": assigneeID, "project_id": projectID,
		"creator_type": is.CreatorType, "creator_id": is.CreatorID,
		"created_at": is.CreatedAt.Format(time.RFC3339), "updated_at": is.UpdatedAt.Format(time.RFC3339),
	}
}

func (s *Server) findIssueLocked(d *directory, ref string) *Issue {
	for _, is := range d.issues {
		if is.ID == ref || strings.EqualFold(is.Identifier, ref) {
			return is
		}
	}
	return nil
}

func split(v string) []string {
	if v == "" {
		return nil
	}
	return strings.Split(v, ",")
}

var categories = map[string][]string{
	"unstarted": {"backlog", "todo"}, "started": {"in_progress", "in_review", "blocked"},
	"done": {"done"}, "closed": {"cancelled"},
}

func (s *Server) listIssues(w http.ResponseWriter, r *http.Request, d *directory) {
	q := r.URL.Query()
	statuses := split(q.Get("statuses"))
	for _, c := range split(q.Get("status_categories")) {
		statuses = append(statuses, categories[c]...)
	}
	s.mu.Lock()
	var match []map[string]any
	for i := len(d.issues) - 1; i >= 0; i-- { // the newest first
		is := d.issues[i]
		switch {
		case len(statuses) > 0 && !slices.Contains(statuses, is.Status),
			q.Get("assignee_id") != "" && is.AssigneeID != q.Get("assignee_id"),
			q.Get("assignee_types") != "" && is.AssigneeType != q.Get("assignee_types"),
			q.Get("project_id") != "" && is.ProjectID != q.Get("project_id"):
			continue
		}
		m := issueJSON(is)
		m["status_name"] = statusNameLocked(d, is.Status)
		match = append(match, m)
	}
	s.mu.Unlock()
	// As Multica v0.14.3: limit 1 to 100 (100 by default), offset, and the
	// total of the filter (internal/handler/issue.go:1638-1652, :1954).
	total := len(match)
	limit, offset := 100, 0
	_, _ = fmt.Sscan(q.Get("limit"), &limit)
	_, _ = fmt.Sscan(q.Get("offset"), &offset)
	if limit < 1 || limit > 100 {
		limit = 100
	}
	match = match[min(max(offset, 0), len(match)):]
	if len(match) > limit {
		match = match[:limit]
	}
	if match == nil {
		match = []map[string]any{}
	}
	writeJSON(w, http.StatusOK, map[string]any{"issues": match, "total": total})
}

// searchIssues is a simple GET /api/issues/search of Multica v0.14.3
// (server/internal/handler/issue.go:1310-1456). The text matches as one
// substring, without case, in the title, the description or a comment. An
// identifier finds only that issue, on the first page. A number matches the
// issue with that number first. Then title, description and comment matches,
// the newest first. Without include_closed, no done or cancelled issues.
// limit is 20 by default and 50 at most. There is no total.
func (s *Server) searchIssues(w http.ResponseWriter, r *http.Request, d *directory) {
	q := r.URL.Query()
	text := strings.ToLower(q.Get("q"))
	if text == "" {
		writeError(w, http.StatusBadRequest, "q parameter is required")
		return
	}
	limit, offset := 20, 0
	if v, err := strconv.Atoi(q.Get("limit")); err == nil && v > 0 {
		limit = min(v, 50)
	}
	if v, err := strconv.Atoi(q.Get("offset")); err == nil && v >= 0 {
		offset = v
	}
	closed := q.Get("include_closed") != "true"
	project := q.Get("project_id")
	skip := func(is *Issue) bool {
		return project != "" && is.ProjectID != project || closed && (is.Status == "done" || is.Status == "cancelled")
	}
	s.mu.Lock()
	var byNumber, byTitle, byDescription, byComment []map[string]any
	found := func(is *Issue, source string) map[string]any {
		m := issueJSON(is)
		m["match_source"] = source
		return m
	}
	if is := s.findIssueLocked(d, text); is != nil && is.ID != text {
		// An identifier: that issue or nothing.
		if !skip(is) && offset == 0 {
			byNumber = append(byNumber, found(is, "title"))
		}
	} else {
		for i := len(d.issues) - 1; i >= 0; i-- { // the newest first
			is := d.issues[i]
			_, number, _ := strings.Cut(strings.ToLower(is.Identifier), "-")
			switch {
			case skip(is):
			case number == text:
				byNumber = append(byNumber, found(is, "title"))
			case strings.Contains(strings.ToLower(is.Title), text):
				byTitle = append(byTitle, found(is, "title"))
			case strings.Contains(strings.ToLower(is.Description), text):
				byDescription = append(byDescription, found(is, "description"))
			case slices.ContainsFunc(d.comments, func(c *Comment) bool {
				return c.IssueID == is.ID && strings.Contains(strings.ToLower(c.Content), text)
			}):
				byComment = append(byComment, found(is, "comment"))
			}
		}
	}
	s.mu.Unlock()
	match := slices.Concat(byNumber, byTitle, byDescription, byComment)
	match = match[min(offset, len(match)):]
	if len(match) > limit {
		match = match[:limit]
	}
	if match == nil {
		match = []map[string]any{}
	}
	writeJSON(w, http.StatusOK, map[string]any{"issues": match})
}

func (s *Server) getIssue(w http.ResponseWriter, r *http.Request, d *directory) {
	s.mu.Lock()
	is := s.findIssueLocked(d, r.PathValue("id"))
	var out map[string]any
	if is != nil {
		out = issueJSON(is)
	}
	s.mu.Unlock()
	if is == nil {
		writeError(w, http.StatusNotFound, "issue not found")
		return
	}
	writeJSON(w, http.StatusOK, out)
}

// targetsLocked returns the agent that an assignee starts: the agent, or the
// leader of a squad. A parked status starts nothing.
func (s *Server) targetsLocked(d *directory, assigneeType, assigneeID, status string) []string {
	if d.parked(status) {
		return nil
	}
	switch assigneeType {
	case "agent":
		return []string{assigneeID}
	case "squad":
		for _, sq := range d.squads {
			if sq[0] == assigneeID {
				return []string{sq[2]}
			}
		}
	}
	return nil
}

func (s *Server) createIssue(w http.ResponseWriter, r *http.Request, d *directory) {
	var in struct {
		Title, Description, Status, Priority string
		AssigneeType                         string `json:"assignee_type"`
		AssigneeID                           string `json:"assignee_id"`
		ProjectID                            string `json:"project_id"`
		AllowDuplicate                       bool   `json:"allow_duplicate"`
	}
	_ = json.NewDecoder(r.Body).Decode(&in)
	if in.Title == "" {
		writeError(w, http.StatusBadRequest, "title is required")
		return
	}
	if len(in.Description) > 65536 {
		writeJSON(w, http.StatusRequestEntityTooLarge, map[string]any{"error": "too long", "code": "field_too_long"})
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if !in.AllowDuplicate {
		for _, is := range d.issues {
			// Like Multica: same title (normalized) in the same project.
			same := strings.EqualFold(strings.Join(strings.Fields(is.Title), " "), strings.Join(strings.Fields(in.Title), " "))
			if same && is.ProjectID == in.ProjectID && is.Status != "done" && is.Status != "cancelled" {
				writeJSON(w, http.StatusConflict, map[string]any{"code": "active_duplicate_issue", "error": "duplicate", "issue": issueJSON(is)})
				return
			}
		}
	}
	ws := r.Header.Get("X-Workspace-ID")
	status := in.Status
	if status == "" {
		status = "todo"
	}
	in.AssigneeType, in.AssigneeID = s.handoffLocked(d, in.AssigneeType, in.AssigneeID, in.ProjectID, status)
	is := s.addIssueLocked(ws, Issue{Title: in.Title, Description: in.Description, Status: in.Status, Priority: in.Priority,
		AssigneeType: in.AssigneeType, AssigneeID: in.AssigneeID, ProjectID: in.ProjectID})
	for _, a := range s.targetsLocked(d, is.AssigneeType, is.AssigneeID, is.Status) {
		s.startLocked(d, is.ID, a, "assign")
	}
	writeJSON(w, http.StatusCreated, issueJSON(is))
}

func (s *Server) startLocked(d *directory, issueID, agentID, source string) {
	s.started = append(s.started, Run{IssueID: issueID, AgentID: agentID, Source: source})
	d.tasks = append(d.tasks, Task{ID: fmt.Sprintf("task-%d", len(d.tasks)+1), AgentID: agentID, IssueID: issueID, Status: "queued"})
}

func (s *Server) updateIssue(w http.ResponseWriter, r *http.Request, d *directory) {
	var in struct {
		AssigneeType string `json:"assignee_type"`
		AssigneeID   string `json:"assignee_id"`
	}
	_ = json.NewDecoder(r.Body).Decode(&in)
	s.mu.Lock()
	defer s.mu.Unlock()
	is := s.findIssueLocked(d, r.PathValue("id"))
	if is == nil {
		writeError(w, http.StatusNotFound, "issue not found")
		return
	}
	is.AssigneeType, is.AssigneeID = in.AssigneeType, in.AssigneeID
	out := issueJSON(is)
	if in.AssigneeType == "agent" || in.AssigneeType == "squad" {
		targets := s.targetsLocked(d, in.AssigneeType, in.AssigneeID, is.Status)
		for _, a := range targets {
			s.startLocked(d, is.ID, a, "assign")
		}
		if len(targets) > 0 {
			out["run_outcome"] = map[string]string{"target_type": in.AssigneeType, "target_id": in.AssigneeID, "status": "queued", "reason_code": ""}
		}
	}
	writeJSON(w, http.StatusOK, out)
}

func (s *Server) previewTrigger(w http.ResponseWriter, r *http.Request, d *directory) {
	var in struct {
		IssueIDs     []string `json:"issue_ids"`
		IsCreate     bool     `json:"is_create"`
		AssigneeType string   `json:"assignee_type"`
		AssigneeID   string   `json:"assignee_id"`
		Status       string   `json:"status"`
		ProjectID    string   `json:"project_id"`
	}
	_ = json.NewDecoder(r.Body).Decode(&in)
	s.mu.Lock()
	defer s.mu.Unlock()
	triggers := []map[string]string{}
	add := func(issueID, status string) {
		typ, id := in.AssigneeType, in.AssigneeID
		if in.IsCreate {
			typ, id = s.handoffLocked(d, typ, id, in.ProjectID, status)
		}
		for _, a := range s.targetsLocked(d, typ, id, status) {
			triggers = append(triggers, map[string]string{"issue_id": issueID, "agent_id": a, "source": "assign"})
		}
	}
	if in.IsCreate {
		st := in.Status
		if st == "" {
			st = "todo"
		}
		add("", st)
	} else {
		for _, id := range in.IssueIDs {
			// Like Multica: only UUIDs; an identifier is skipped.
			if is := s.findIssueLocked(d, id); is != nil && is.ID == id {
				add(id, is.Status)
			}
		}
	}
	if s.blind {
		triggers = []map[string]string{}
	}
	writeJSON(w, http.StatusOK, map[string]any{"triggers": triggers, "total_count": len(triggers)})
}

var mentionRe = regexp.MustCompile(`mention://(agent|squad)/([A-Za-z0-9-]+)`)

type commentTrigger struct {
	agentID, source, targetType, targetID string
	explicit                              bool
}

func (s *Server) commentTriggersLocked(d *directory, is *Issue, content string) []commentTrigger {
	var out []commentTrigger
	// A comment starts the assignee in every status, also in a parked backlog
	// (TestContractBacklog).
	if is.AssigneeType == "agent" {
		out = append(out, commentTrigger{agentID: is.AssigneeID, source: "issue_assignee"})
	}
	for _, m := range mentionRe.FindAllStringSubmatch(content, -1) {
		if m[1] == "agent" {
			out = append(out, commentTrigger{m[2], "mention_agent", "agent", m[2], true})
			continue
		}
		for _, sq := range d.squads {
			if sq[0] == m[2] {
				out = append(out, commentTrigger{sq[2], "mention_squad_leader", "squad", m[2], true})
			}
		}
	}
	return out
}

func (s *Server) agentNameLocked(d *directory, id string) string {
	for _, a := range d.agents {
		if a[0] == id {
			return a[1]
		}
	}
	return ""
}

func (s *Server) previewComment(w http.ResponseWriter, r *http.Request, d *directory) {
	var in struct{ Content string }
	_ = json.NewDecoder(r.Body).Decode(&in)
	s.mu.Lock()
	defer s.mu.Unlock()
	is := s.findIssueLocked(d, r.PathValue("id"))
	if is == nil {
		writeError(w, http.StatusNotFound, "issue not found")
		return
	}
	agents := []map[string]string{}
	if !s.blind {
		for _, t := range s.commentTriggersLocked(d, is, in.Content) {
			agents = append(agents, map[string]string{"id": t.agentID, "name": s.agentNameLocked(d, t.agentID), "source": t.source, "reason": "x"})
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{"agents": agents})
}

func (s *Server) addComment(w http.ResponseWriter, r *http.Request, d *directory) {
	var in struct{ Content string }
	_ = json.NewDecoder(r.Body).Decode(&in)
	if len(in.Content) > 65536 {
		writeJSON(w, http.StatusRequestEntityTooLarge, map[string]any{"error": "too long", "code": "field_too_long"})
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.idemKeys = append(s.idemKeys, r.Header.Get("Idempotency-Key"))
	is := s.findIssueLocked(d, r.PathValue("id"))
	if is == nil {
		writeError(w, http.StatusNotFound, "issue not found")
		return
	}
	c := &Comment{ID: fmt.Sprintf("comment-%03d", len(d.comments)+1), IssueID: is.ID, AuthorType: "member", Content: in.Content,
		CreatedAt: issueEpoch.Add(time.Hour + time.Duration(len(d.comments))*time.Minute)}
	d.comments = append(d.comments, c)
	outcomes := []map[string]string{}
	for _, t := range s.commentTriggersLocked(d, is, in.Content) {
		s.startLocked(d, is.ID, t.agentID, t.source)
		if t.explicit {
			outcomes = append(outcomes, map[string]string{"target_type": t.targetType, "target_id": t.targetID, "status": "queued", "reason_code": ""})
		}
	}
	writeJSON(w, http.StatusCreated, map[string]any{"id": c.ID, "issue_id": is.ID, "author_type": "member",
		"author_id": "", "content": c.Content, "trigger_outcomes": outcomes})
}

// CommentCap is the most comments of one GET /api/issues/{id}/comments with
// since (comment.go, commentHardCap).
const CommentCap = 2000

func (s *Server) listComments(w http.ResponseWriter, r *http.Request, d *directory) {
	s.mu.Lock()
	defer s.mu.Unlock()
	is := s.findIssueLocked(d, r.PathValue("id"))
	if is == nil {
		writeError(w, http.StatusNotFound, "issue not found")
		return
	}
	q := r.URL.Query()
	var since time.Time
	if v := q.Get("since"); v != "" {
		var err error
		if since, err = time.Parse(time.RFC3339Nano, v); err != nil {
			writeError(w, http.StatusBadRequest, "invalid since parameter; expected RFC3339 format")
			return
		}
	}
	byID := map[string]*Comment{}
	for _, c := range d.comments {
		byID[c.ID] = c
	}
	// As Multica v0.14.3 (comment.sql, ListRecentThreadCommentsForIssue):
	// recent counts whole threads, the threads go by last activity and the
	// comments of a thread by time. since drops comments after that.
	threads := map[string][]*Comment{}
	for _, c := range d.comments {
		if c.IssueID == is.ID {
			root := c
			for root.ParentID != "" {
				root = byID[root.ParentID]
			}
			threads[root.ID] = append(threads[root.ID], c)
		}
	}
	byTime := func(a, b *Comment) int {
		if n := a.CreatedAt.Compare(b.CreatedAt); n != 0 {
			return n
		}
		return strings.Compare(a.ID, b.ID)
	}
	list := make([][]*Comment, 0, len(threads))
	for _, th := range threads {
		slices.SortFunc(th, byTime)
		list = append(list, th)
	}
	slices.SortFunc(list, func(a, b []*Comment) int { return byTime(a[len(a)-1], b[len(b)-1]) })
	if n, err := strconv.Atoi(q.Get("recent")); err == nil && n > 0 && len(list) > n {
		list = list[len(list)-n:]
	}
	out := []map[string]any{}
	comments := slices.Concat(list...)
	if q.Get("recent") == "" && !since.IsZero() {
		// since alone: the comments by time, the oldest first, up to the cap
		// (comment.go, commentHardCap and HeaderCommentsTruncated).
		comments = slices.DeleteFunc(comments, func(c *Comment) bool { return !c.CreatedAt.After(since) })
		slices.SortFunc(comments, byTime)
		if len(comments) > CommentCap {
			comments = comments[:CommentCap]
			w.Header().Set("X-Comments-Truncated", "true")
		}
	}
	for _, c := range comments {
		if !since.IsZero() && !c.CreatedAt.After(since) {
			continue
		}
		m := map[string]any{"id": c.ID, "issue_id": c.IssueID, "author_type": c.AuthorType, "author_id": c.AuthorID,
			"type": cmp.Or(c.Type, "comment"), "content": c.Content, "parent_id": nil, "created_at": c.CreatedAt.UTC().Format(time.RFC3339)}
		if c.ParentID != "" {
			m["parent_id"] = c.ParentID
		}
		if c.Deleted {
			m["content"], m["deleted_at"] = "", c.CreatedAt.UTC().Format(time.RFC3339)
		}
		if q.Get("summary") == "true" {
			r := []rune(m["content"].(string))
			m["content_truncated"] = len(r) > 200
			if len(r) > 200 {
				m["content"] = string(r[:200]) + "…"
			}
		}
		out = append(out, m)
	}
	writeJSON(w, http.StatusOK, out)
}

func taskJSON(t Task) map[string]any {
	tm := func(v time.Time) any {
		if v.IsZero() {
			return nil
		}
		return v.UTC().Format(time.RFC3339)
	}
	return map[string]any{"id": t.ID, "agent_id": t.AgentID, "issue_id": t.IssueID, "status": t.Status,
		"started_at": tm(t.StartedAt), "completed_at": tm(t.CompletedAt)}
}

func (s *Server) tasksLocked(d *directory, issueRef string, active bool) ([]map[string]any, bool) {
	is := s.findIssueLocked(d, issueRef)
	if is == nil {
		return nil, false
	}
	out := []map[string]any{}
	for _, t := range d.tasks {
		isActive := slices.Contains([]string{"queued", "dispatched", "running", "waiting_local_directory"}, t.Status)
		if t.IssueID == is.ID && (!active || isActive) {
			out = append(out, taskJSON(t))
		}
	}
	return out, true
}

func (s *Server) activeTask(w http.ResponseWriter, r *http.Request, d *directory) {
	s.mu.Lock()
	out, ok := s.tasksLocked(d, r.PathValue("id"), true)
	s.mu.Unlock()
	if !ok {
		writeError(w, http.StatusNotFound, "issue not found")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"tasks": out})
}

func (s *Server) taskRuns(w http.ResponseWriter, r *http.Request, d *directory) {
	s.mu.Lock()
	out, ok := s.tasksLocked(d, r.PathValue("id"), false)
	s.mu.Unlock()
	if !ok {
		writeError(w, http.StatusNotFound, "issue not found")
		return
	}
	writeJSON(w, http.StatusOK, out)
}

func (s *Server) workingAgents(w http.ResponseWriter, _ *http.Request, d *directory) {
	s.mu.Lock()
	out := slices.Clone(d.working)
	s.mu.Unlock()
	if out == nil {
		out = []map[string]any{}
	}
	writeJSON(w, http.StatusOK, out)
}

func (s *Server) childProgress(w http.ResponseWriter, _ *http.Request, d *directory) {
	s.mu.Lock()
	out := []map[string]any{}
	for id, p := range d.progress {
		out = append(out, map[string]any{"parent_issue_id": id, "total": p[0], "done": p[1]})
	}
	s.mu.Unlock()
	writeJSON(w, http.StatusOK, map[string]any{"progress": out})
}

func (s *Server) members(w http.ResponseWriter, r *http.Request, u *user, _ string) {
	ws := r.PathValue("wsid")
	s.mu.Lock()
	defer s.mu.Unlock()
	if !memberOf(u, ws) {
		writeError(w, http.StatusNotFound, "workspace not found")
		return
	}
	d := s.dirLocked(ws)
	guests := slices.Contains(split(r.Header.Get("X-Client-Capabilities")), "workspace-guests-v1")
	out := []map[string]any{}
	for _, m := range d.members {
		row := map[string]any{"id": "m-" + m[0], "workspace_id": ws, "user_id": m[0], "name": m[1], "role": "member",
			"created_at": "2026-11-01T10:00:00Z",
			"email":      MemberEmail(m[0]), "avatar_url": "https://avatars.example.com/" + m[0]}
		maps.Copy(row, d.memberJSON[m[0]])
		if row["role"] == "guest" && !guests {
			continue
		}
		out = append(out, row)
	}
	writeJSON(w, http.StatusOK, out)
}

func (s *Server) agents(w http.ResponseWriter, r *http.Request, d *directory) {
	s.mu.Lock()
	out := []map[string]any{}
	for _, a := range d.agents {
		m := map[string]any{"id": a[0], "name": a[1], "archived_at": nil}
		for k, v := range d.agentJSON[a[0]] {
			m[k] = v
		}
		if m["archived_at"] != nil && r.URL.Query().Get("include_archived") != "true" {
			continue
		}
		out = append(out, m)
	}
	s.mu.Unlock()
	writeJSON(w, http.StatusOK, out)
}

func (s *Server) squads(w http.ResponseWriter, _ *http.Request, d *directory) {
	s.mu.Lock()
	out := []map[string]any{}
	for _, sq := range d.squads {
		row := map[string]any{"id": sq[0], "name": sq[1], "leader_id": sq[2], "archived_at": nil}
		maps.Copy(row, d.squadJSON[sq[0]])
		out = append(out, row)
	}
	s.mu.Unlock()
	writeJSON(w, http.StatusOK, out)
}

func (s *Server) projects(w http.ResponseWriter, r *http.Request, d *directory) {
	q := r.URL.Query()
	limit, offset := 0, 0
	for name, v := range map[string]*int{"limit": &limit, "offset": &offset} {
		if q.Get(name) == "" {
			continue
		}
		n, err := strconv.Atoi(q.Get(name))
		if err != nil || n < 0 || (name == "limit" && (n < 1 || n > 200)) {
			writeError(w, http.StatusBadRequest, "invalid "+name)
			return
		}
		*v = n
	}
	s.mu.Lock()
	out := []map[string]any{}
	for _, p := range d.projects {
		row := map[string]any{"id": p[0], "title": p[1], "status": "planned"}
		maps.Copy(row, d.projectJSON[p[0]])
		out = append(out, row)
	}
	s.mu.Unlock()
	total := len(out)
	out = out[min(offset, total):]
	if limit > 0 {
		out = out[:min(limit, len(out))]
	}
	writeJSON(w, http.StatusOK, map[string]any{"projects": out, "total": total, "has_more": offset+len(out) < total})
}
