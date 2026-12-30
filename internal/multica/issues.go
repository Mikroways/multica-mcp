package multica

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"
)

// Endpoints of the issue tools, as in Multica v0.14.3.
// Every call sends X-Workspace-ID.

// Issue is the part of IssueResponse that the tools use.
// status_category is not here: in v0.14.3 it is the old seven-value enum.
type Issue struct {
	ID           string `json:"id"`
	Identifier   string `json:"identifier"`
	Title        string `json:"title"`
	Description  string `json:"description"`
	Status       string `json:"status"`
	StatusName   string `json:"status_name"`
	Priority     string `json:"priority"`
	AssigneeType string `json:"assignee_type"`
	AssigneeID   string `json:"assignee_id"`
	ProjectID    string `json:"project_id"`
	CreatorType  string `json:"creator_type"` // member or agent
	CreatorID    string `json:"creator_id"`
	CreatedAt    Time   `json:"created_at"`
	UpdatedAt    Time   `json:"updated_at"`
}

// Time is a time of Multica (RFC 3339). An empty, null or bad value is the
// zero time: one bad time does not break a whole list.
type Time struct{ time.Time }

// UnmarshalJSON reads an RFC 3339 string.
func (t *Time) UnmarshalJSON(b []byte) error {
	t.Time = time.Time{}
	var s string
	if json.Unmarshal(b, &s) != nil || s == "" {
		return nil
	}
	if v, err := time.Parse(time.RFC3339Nano, s); err == nil {
		t.Time = v.UTC()
	}
	return nil
}

// IssueList is the response of GET /api/issues.
type IssueList struct {
	Issues []Issue `json:"issues"`
	Total  int     `json:"total"`
}

// IssueFilter holds the filters of GET /api/issues.
type IssueFilter struct {
	Statuses     []string // status keys (todo, in_progress, ...)
	Categories   []string // unstarted, started, done, closed
	AssigneeType string   // member, agent or squad
	AssigneeID   string
	ProjectID    string
	Limit        int // 1 to 100
	Offset       int // issues to skip; the order is stable (internal/handler/issue.go:1933-1940)
}

// SearchFilter holds the parameters of GET /api/issues/search (Multica v0.14.3,
// server/internal/handler/issue.go:1310-1456).
type SearchFilter struct {
	Query         string // words, a title, a number or an identifier (MW-7)
	ProjectID     string
	IncludeClosed bool // also done and cancelled; Multica leaves them out by default
	Limit         int  // 1 to 50; Multica uses 20 by default and 50 at most
	Offset        int  // issues to skip; the order is stable (issue.go:1210, issue_id ASC)
}

// FoundIssue is one result of a search. MatchSource is title, description
// or comment. The search gives no total.
type FoundIssue struct {
	Issue
	MatchSource string `json:"match_source"`
}

// Comment is the part of CommentResponse that the tools use.
// Multica gives no author name: the tools resolve AuthorID.
type Comment struct {
	ID         string `json:"id"`
	AuthorType string `json:"author_type"` // member, agent, system or plugin
	AuthorID   string `json:"author_id"`
	Content    string `json:"content"`
	CreatedAt  Time   `json:"created_at"`
	// Truncated: Content is the short form of Multica (summary=true).
	Truncated bool `json:"content_truncated"`
}

// NewIssue is the body of POST /api/issues. Empty fields are not sent.
type NewIssue struct {
	Title          string `json:"title"`
	Description    string `json:"description,omitempty"`
	Status         string `json:"status,omitempty"`
	Priority       string `json:"priority,omitempty"`
	AssigneeType   string `json:"assignee_type,omitempty"`
	AssigneeID     string `json:"assignee_id,omitempty"`
	ProjectID      string `json:"project_id,omitempty"`
	AllowDuplicate bool   `json:"allow_duplicate,omitempty"`
}

// Outcome is a run_outcome or one of the trigger_outcomes.
// Status is queued, coalesced, deferred, steered or blocked.
type Outcome struct {
	TargetType string `json:"target_type"` // agent or squad
	TargetID   string `json:"target_id"`
	Status     string `json:"status"`
	ReasonCode string `json:"reason_code"`
}

// Started reports whether a run starts now: queued, coalesced (merged into a
// pending run) or steered. deferred waits (for example, backlog or
// suppress_run) and blocked does not start (internal/handler/admission.go).
func (o Outcome) Started() bool {
	switch o.Status {
	case "queued", "coalesced", "steered":
		return true
	}
	return false
}

// TriggerPreview is the body of POST /api/issues/preview-trigger.
// IssueIDs must be UUIDs: Multica skips an identifier such as MW-7.
type TriggerPreview struct {
	IssueIDs     []string `json:"issue_ids"`
	IsCreate     bool     `json:"is_create"`
	AssigneeType string   `json:"assignee_type,omitempty"`
	AssigneeID   string   `json:"assignee_id,omitempty"`
	Status       string   `json:"status,omitempty"`
	ProjectID    string   `json:"project_id,omitempty"`
}

// PreviewAgent is an agent that a comment starts.
type PreviewAgent struct {
	ID     string `json:"id"`
	Name   string `json:"name"`
	Source string `json:"source"`
}

// Task is the part of AgentTaskResponse that the tools use.
// Status: queued, dispatched, running, waiting_local_directory, deferred,
// completed, failed or cancelled.
type Task struct {
	ID          string    `json:"id"`
	AgentID     string    `json:"agent_id"`
	IssueID     string    `json:"issue_id"`
	Status      string    `json:"status"`
	StartedAt   time.Time `json:"started_at"`
	CompletedAt time.Time `json:"completed_at"`
}

// WorkingAgent is one element of GET /api/working-agents.
type WorkingAgent struct {
	ID           string   `json:"id"`
	Name         string   `json:"name"`
	RunningTasks int      `json:"running_task_count"`
	IssueIDs     []string `json:"issue_ids"`
}

// Progress is the progress of the sub-issues of one issue.
type Progress struct{ Total, Done int }

// Agent is an agent of a workspace (not archived). It is an allow-list of
// the fields of AgentResponse (agent.go:58-146 in v0.14.3): the response also
// has instructions, system_instructions, mcp_config, custom_args and
// runtime_config, and this struct never reads them.
type Agent struct {
	ID          string `json:"id"`
	Name        string `json:"name"`
	Description string `json:"description"`
	Visibility  string `json:"visibility"` // workspace or private
	RuntimeID   string `json:"runtime_id"` // "" when the agent has no runtime
	Model       string `json:"model"`
	Status      string `json:"status"`   // idle, working, blocked, error or offline
	OwnerID     string `json:"owner_id"` // a user ID; null is ""
}

// Squad is a squad of a workspace. Multica starts its leader. It is an
// allow-list: Multica also sends the instructions (squad.go:26-42).
type Squad struct {
	ID          string `json:"id"`
	Name        string `json:"name"`
	Description string `json:"description"`
	LeaderID    string `json:"leader_id"` // an agent ID, also of an agent that the user cannot see
	MemberCount int    `json:"member_count"`
}

// Project is a project of a workspace. Status is planned, in_progress, paused,
// completed or cancelled.
type Project struct {
	ID     string `json:"id"`
	Title  string `json:"title"`
	Status string `json:"status"`
}

func (c *Client) ws(method, route, path, bearer, workspace string) call {
	return call{method: method, route: route, path: path, bearer: bearer, workspace: workspace}
}

func esc(s string) string { return url.PathEscape(s) }

// ListIssues returns the issues that match f, the most recently updated first.
func (c *Client) ListIssues(ctx context.Context, bearer, workspace string, f IssueFilter) (IssueList, error) {
	q := url.Values{}
	if len(f.Statuses) > 0 {
		q.Set("statuses", strings.Join(f.Statuses, ","))
	}
	if len(f.Categories) > 0 {
		q.Set("status_categories", strings.Join(f.Categories, ","))
	}
	if f.AssigneeID != "" {
		q.Set("assignee_id", f.AssigneeID)
	}
	if f.AssigneeType != "" {
		q.Set("assignee_types", f.AssigneeType)
	}
	if f.ProjectID != "" {
		q.Set("project_id", f.ProjectID)
	}
	if f.Limit > 0 {
		q.Set("limit", strconv.Itoa(f.Limit))
	}
	if f.Offset > 0 {
		q.Set("offset", strconv.Itoa(f.Offset))
	}
	q.Set("sort", "updated_at")
	q.Set("direction", "desc")
	var out IssueList
	err := c.send(ctx, c.ws(http.MethodGet, "/api/issues", "/api/issues?"+q.Encode(), bearer, workspace), nil, &out)
	return out, err
}

// SearchIssues looks for issues by text in the title, the description and the
// comments. A number or an identifier finds that issue first. The query string
// carries the text: the route of an error does not.
func (c *Client) SearchIssues(ctx context.Context, bearer, workspace string, f SearchFilter) ([]FoundIssue, error) {
	q := url.Values{}
	q.Set("q", f.Query)
	if f.ProjectID != "" {
		q.Set("project_id", f.ProjectID)
	}
	if f.IncludeClosed {
		q.Set("include_closed", "true")
	}
	if f.Limit > 0 {
		q.Set("limit", strconv.Itoa(f.Limit))
	}
	if f.Offset > 0 {
		q.Set("offset", strconv.Itoa(f.Offset))
	}
	var out struct {
		Issues []FoundIssue `json:"issues"`
	}
	const route = "/api/issues/search"
	err := c.send(ctx, c.ws(http.MethodGet, route, route+"?"+q.Encode(), bearer, workspace), nil, &out)
	return out.Issues, err
}

// GetIssue returns an issue by UUID or identifier (MW-7).
func (c *Client) GetIssue(ctx context.Context, bearer, workspace, ref string) (Issue, error) {
	var out Issue
	err := c.send(ctx, c.ws(http.MethodGet, "/api/issues/{id}", "/api/issues/"+esc(ref), bearer, workspace), nil, &out)
	return out, err
}

// LatestComments returns the last n comments of an issue, the oldest first.
// With from, only the comments created at from or later. more tells that there
// are other comments before them (and not before from).
//
// The recent parameter of Multica v0.14.3 counts threads, not comments, and
// the response goes thread by thread (comment.sql,
// ListRecentThreadCommentsForIssue). The last n comments are always in the n
// threads with the most recent activity: this asks for n+1 threads, puts the
// comments in order of time and takes the last n. A deleted comment with
// replies stays in Multica without content: it does not count.
//
// The size of the response is the size of all the comments of those threads.
// If it is too large, this finds the last n comments in the short form
// (Multica cuts each comment at 200 characters) and reads them again whole,
// from the date of the first one. If they still do not fit, or that read gets
// no answer, they stay in the short form (Truncated). If the short form is also too large, the error is ErrTooLarge.
func (c *Client) LatestComments(ctx context.Context, bearer, workspace, issueID string, n int, from time.Time) (list []Comment, more bool, err error) {
	list, err = c.threadComments(ctx, bearer, workspace, issueID, n+1, from, false)
	short := errors.Is(err, ErrTooLarge)
	if short {
		list, err = c.threadComments(ctx, bearer, workspace, issueID, n+1, from, true)
	}
	if err != nil {
		return nil, false, err
	}
	if len(list) > n {
		list, more = list[len(list)-n:], true
	}
	if !short || len(list) == 0 || list[0].CreatedAt.IsZero() {
		return list, more, nil
	}
	whole, err := c.threadComments(ctx, bearer, workspace, issueID, n+1, list[0].CreatedAt.Time, false)
	switch {
	case errors.Is(err, ErrTooLarge) || IsUnavailable(err):
		return list, more, nil
	case err != nil:
		return nil, false, err
	}
	for i := range list {
		if j := slices.IndexFunc(whole, func(w Comment) bool { return w.ID == list[i].ID }); j >= 0 {
			list[i] = whole[j]
		}
	}
	return list, more, nil
}

// threadComments returns the comments of the threads with the most recent
// activity, in order of time, without the deleted ones. With from, only the
// comments created at from or later.
func (c *Client) threadComments(ctx context.Context, bearer, workspace, issueID string, threads int, from time.Time, short bool) ([]Comment, error) {
	q := url.Values{"recent": {strconv.Itoa(threads)}}
	if short {
		q.Set("summary", "true")
	}
	if !from.IsZero() {
		// since is exclusive, and Multica keeps microseconds.
		q.Set("since", from.UTC().Add(-time.Microsecond).Format(time.RFC3339Nano))
	}
	var rows []struct {
		Comment
		DeletedAt *string `json:"deleted_at"`
	}
	err := c.send(ctx, c.ws(http.MethodGet, "/api/issues/{id}/comments",
		"/api/issues/"+esc(issueID)+"/comments?"+q.Encode(), bearer, workspace), nil, &rows)
	if err != nil {
		return nil, err
	}
	list := make([]Comment, 0, len(rows))
	for _, r := range rows {
		if r.DeletedAt == nil {
			list = append(list, r.Comment)
		}
	}
	slices.SortStableFunc(list, func(a, b Comment) int {
		if d := a.CreatedAt.Compare(b.CreatedAt.Time); d != 0 {
			return d
		}
		// Multica gives the time in seconds. Almost all the IDs are UUIDv7,
		// in order of time; a few internal comments have a random UUID.
		return strings.Compare(a.ID, b.ID)
	})
	return list, nil
}

// CommentAuthor tells who wrote a comment, its type and when. It has no text:
// Multica sends it, and the client does not read it.
type CommentAuthor struct {
	AuthorType string `json:"author_type"` // member, agent, system or plugin
	AuthorID   string `json:"author_id"`
	Type       string `json:"type"` // comment, progress_update, status_change or system
	CreatedAt  Time   `json:"created_at"`
}

// commentsTruncatedHeader marks a list of comments that Multica cut: 2000 at
// most (comment.go, HeaderCommentsTruncated).
const commentsTruncatedHeader = "X-Comments-Truncated"

// CommentAuthors returns the authors of the comments of an issue created at
// from or later, the oldest first, without the deleted ones. more tells that
// Multica left the most recent ones out. summary=true makes the response
// smaller: Multica cuts each text at 200 characters.
func (c *Client) CommentAuthors(ctx context.Context, bearer, workspace, issueID string, from time.Time) (list []CommentAuthor, more bool, err error) {
	// since is exclusive, and Multica keeps microseconds.
	q := url.Values{"summary": {"true"}, "since": {from.UTC().Add(-time.Microsecond).Format(time.RFC3339Nano)}}
	var rows []struct {
		CommentAuthor
		DeletedAt *string `json:"deleted_at"`
	}
	var truncated string
	cl := c.ws(http.MethodGet, "/api/issues/{id}/comments", "/api/issues/"+esc(issueID)+"/comments?"+q.Encode(), bearer, workspace)
	cl.header, cl.headerOut = commentsTruncatedHeader, &truncated
	if err := c.send(ctx, cl, nil, &rows); err != nil {
		return nil, false, err
	}
	list = make([]CommentAuthor, 0, len(rows))
	for _, r := range rows {
		if r.DeletedAt == nil {
			list = append(list, r.CommentAuthor)
		}
	}
	return list, truncated == "true", nil
}

// CreateIssue creates an issue. A 409 with Code "active_duplicate_issue" means
// that an equal active issue exists (use AllowDuplicate).
func (c *Client) CreateIssue(ctx context.Context, bearer, workspace string, in NewIssue) (Issue, error) {
	var out Issue
	err := c.send(ctx, c.ws(http.MethodPost, "/api/issues", "/api/issues", bearer, workspace), in, &out)
	return out, err
}

// AssignIssue changes the assignee. The outcome is nil when Multica decided no run.
func (c *Client) AssignIssue(ctx context.Context, bearer, workspace, issueID, assigneeType, assigneeID string) (Issue, *Outcome, error) {
	var out struct {
		Issue
		RunOutcome *Outcome `json:"run_outcome"`
	}
	in := map[string]string{"assignee_type": assigneeType, "assignee_id": assigneeID}
	err := c.send(ctx, c.ws(http.MethodPut, "/api/issues/{id}", "/api/issues/"+esc(issueID), bearer, workspace), in, &out)
	return out.Issue, out.RunOutcome, err
}

// AddComment adds a comment. key is the Idempotency-Key. The outcomes cover
// only explicit mentions: a run of the assignee does not appear.
func (c *Client) AddComment(ctx context.Context, bearer, workspace, issueID, content, key string) (Comment, []Outcome, error) {
	var out struct {
		Comment
		TriggerOutcomes []Outcome `json:"trigger_outcomes"`
	}
	cl := c.ws(http.MethodPost, "/api/issues/{id}/comments", "/api/issues/"+esc(issueID)+"/comments", bearer, workspace)
	cl.idempotencyKey = key
	err := c.send(ctx, cl, map[string]string{"content": content}, &out)
	return out.Comment, out.TriggerOutcomes, err
}

// PreviewTrigger returns the IDs of the agents that an assignment or a new
// issue starts. It has no side effects. For a squad, the ID is the leader.
func (c *Client) PreviewTrigger(ctx context.Context, bearer, workspace string, in TriggerPreview) ([]string, error) {
	if in.IssueIDs == nil || in.IsCreate {
		in.IssueIDs = []string{}
	}
	var out struct {
		Triggers []struct {
			AgentID string `json:"agent_id"`
		} `json:"triggers"`
	}
	const route = "/api/issues/preview-trigger"
	if err := c.send(ctx, c.ws(http.MethodPost, route, route, bearer, workspace), in, &out); err != nil {
		return nil, err
	}
	ids := make([]string, 0, len(out.Triggers))
	for _, t := range out.Triggers {
		ids = append(ids, t.AgentID)
	}
	return ids, nil
}

// PreviewComment returns the agents that a comment starts. It has no side effects.
func (c *Client) PreviewComment(ctx context.Context, bearer, workspace, issueID, content string) ([]PreviewAgent, error) {
	var out struct {
		Agents []PreviewAgent `json:"agents"`
	}
	cl := c.ws(http.MethodPost, "/api/issues/{id}/comments/trigger-preview",
		"/api/issues/"+esc(issueID)+"/comments/trigger-preview", bearer, workspace)
	err := c.send(ctx, cl, map[string]string{"content": content}, &out)
	return out.Agents, err
}

// ActiveTasks returns the tasks of an issue that are queued, dispatched,
// running or waiting for a local directory.
func (c *Client) ActiveTasks(ctx context.Context, bearer, workspace, issueID string) ([]Task, error) {
	var out struct {
		Tasks []Task `json:"tasks"`
	}
	err := c.send(ctx, c.ws(http.MethodGet, "/api/issues/{id}/active-task",
		"/api/issues/"+esc(issueID)+"/active-task", bearer, workspace), nil, &out)
	return out.Tasks, err
}

// TaskRuns returns the run history of an issue.
func (c *Client) TaskRuns(ctx context.Context, bearer, workspace, issueID string) ([]Task, error) {
	var out []Task
	err := c.send(ctx, c.ws(http.MethodGet, "/api/issues/{id}/task-runs",
		"/api/issues/"+esc(issueID)+"/task-runs", bearer, workspace), nil, &out)
	return out, err
}

// WorkingAgents returns the agents with running tasks on issues.
func (c *Client) WorkingAgents(ctx context.Context, bearer, workspace string) ([]WorkingAgent, error) {
	var out []WorkingAgent
	err := c.send(ctx, c.ws(http.MethodGet, "/api/working-agents", "/api/working-agents?type=issue", bearer, workspace), nil, &out)
	return out, err
}

// ChildProgress returns the progress of the sub-issues of every parent issue
// of the workspace, by parent issue ID.
func (c *Client) ChildProgress(ctx context.Context, bearer, workspace string) (map[string]Progress, error) {
	var out struct {
		Progress []struct {
			ParentIssueID string `json:"parent_issue_id"`
			Total         int    `json:"total"`
			Done          int    `json:"done"`
		} `json:"progress"`
	}
	const route = "/api/issues/child-progress"
	if err := c.send(ctx, c.ws(http.MethodGet, route, route, bearer, workspace), nil, &out); err != nil {
		return nil, err
	}
	m := make(map[string]Progress, len(out.Progress))
	for _, p := range out.Progress {
		m[p.ParentIssueID] = Progress{Total: p.Total, Done: p.Done}
	}
	return m, nil
}

// Agents returns the agents of a workspace that are not archived.
func (c *Client) Agents(ctx context.Context, bearer, workspace string) ([]Agent, error) {
	var out []Agent
	err := c.send(ctx, c.ws(http.MethodGet, "/api/agents", "/api/agents?workspace_id="+url.QueryEscape(workspace),
		bearer, workspace), nil, &out)
	return out, err
}

// AllAgents returns the agents of a workspace, also the archived ones.
func (c *Client) AllAgents(ctx context.Context, bearer, workspace string) ([]Agent, error) {
	var out []Agent
	err := c.send(ctx, c.ws(http.MethodGet, "/api/agents", "/api/agents?include_archived=true&workspace_id="+url.QueryEscape(workspace),
		bearer, workspace), nil, &out)
	return out, err
}

// Squads returns the squads of a workspace that are not archived, the oldest
// first.
func (c *Client) Squads(ctx context.Context, bearer, workspace string) ([]Squad, error) {
	var raw []struct {
		Squad
		ArchivedAt *string `json:"archived_at"`
	}
	if err := c.send(ctx, c.ws(http.MethodGet, "/api/squads", "/api/squads", bearer, workspace), nil, &raw); err != nil {
		return nil, err
	}
	out := make([]Squad, 0, len(raw))
	for _, s := range raw {
		if s.ArchivedAt == nil || *s.ArchivedAt == "" {
			out = append(out, s.Squad)
		}
	}
	return out, nil
}

// Projects returns the projects of a workspace that are not archived.
func (c *Client) Projects(ctx context.Context, bearer, workspace string) ([]Project, error) {
	var out struct {
		Projects []Project `json:"projects"`
	}
	err := c.send(ctx, c.ws(http.MethodGet, "/api/projects", "/api/projects?workspace_id="+url.QueryEscape(workspace),
		bearer, workspace), nil, &out)
	return out.Projects, err
}

// TableQuery is the query of the issue table of Multica v0.14.3
// (POST /api/issues/table/rows and /facets,
// server/internal/handler/issue_table_query.go). The scope is the whole
// workspace. Empty fields are no filter.
type TableQuery struct {
	Statuses     []string // status keys
	AssigneeType string   // member, agent or squad; with AssigneeID
	AssigneeID   string
	ProjectID    string
	// DateField is created_at or updated_at. Multica filters by one date
	// field per query: Start <= field < End. Both are required.
	DateField  string
	Start, End time.Time
	// Sort is updated_at (also "") or created_at, always the most recent
	// first. With created_at, an update between 2 pages does not move an issue.
	Sort string
}

// TablePage is one page of the issue table, the most recently updated first.
// Multica gives Total only on the first page (no cursor): 0 after it
// (issue_table_rows.go:468-478).
type TablePage struct {
	Issues     []Issue
	Total      int
	NextCursor string
}

// FacetCount is a value of a facet and its number of issues. The assignee key
// and the creator keys are "type:id"; "__none__" is no assignee or no project.
type FacetCount struct {
	Key   string
	Count int
}

// Facets holds the counts of the issue table, by facet kind.
type Facets struct {
	Total                              int
	Status, Assignee, Creator, Project []FacetCount
}

// IssueStatus is a status of the workspace catalog.
type IssueStatus struct {
	Key  string `json:"key"`
	Name string `json:"name"`
	// Category in v0.14.3 is the old seven-value behavior (backlog, todo,
	// in_progress, in_review, blocked, done or cancelled), also for a custom
	// status. A newer Multica can send the lifecycle category (unstarted,
	// started, done or closed).
	Category string `json:"category"`
}

type tableActor struct {
	Type string `json:"type"`
	ID   string `json:"id"`
}

type tableDate struct {
	Field string `json:"field"`
	Start string `json:"start"`
	End   string `json:"end"`
}

type tableFilters struct {
	Statuses   []string     `json:"statuses,omitempty"`
	Assignees  []tableActor `json:"assignees,omitempty"`
	ProjectIDs []string     `json:"project_ids,omitempty"`
	Date       *tableDate   `json:"date,omitempty"`
}

type tableSpec struct {
	Scope   map[string]string `json:"scope"`
	Filters tableFilters      `json:"filters"`
	Sort    map[string]string `json:"sort"`
}

// spec is the "query" of a table request. Multica rejects unknown fields.
func (q TableQuery) spec() tableSpec {
	s := tableSpec{
		Scope: map[string]string{"kind": "workspace"},
		Sort:  map[string]string{"field": "updated_at", "direction": "desc"},
	}
	if q.Sort != "" {
		s.Sort["field"] = q.Sort
	}
	if len(q.Statuses) > 0 {
		s.Filters.Statuses = q.Statuses
	}
	if q.AssigneeID != "" {
		s.Filters.Assignees = []tableActor{{Type: q.AssigneeType, ID: q.AssigneeID}}
	}
	if q.ProjectID != "" {
		s.Filters.ProjectIDs = []string{q.ProjectID}
	}
	if q.DateField != "" {
		s.Filters.Date = &tableDate{Field: q.DateField,
			Start: q.Start.UTC().Format(time.RFC3339Nano), End: q.End.UTC().Format(time.RFC3339Nano)}
	}
	return s
}

// IssueTableRows returns one page of the issue table, without groups and
// without hierarchy. limit is 1 to 100. cursor is the NextCursor of the
// page before, or "" for the first page.
func (c *Client) IssueTableRows(ctx context.Context, bearer, workspace string, q TableQuery, limit int, cursor string) (TablePage, error) {
	page := map[string]any{"limit": limit}
	if cursor != "" {
		page["cursor"] = cursor
	}
	in := map[string]any{
		"query":     q.spec(),
		"group":     map[string]string{"kind": "none"},
		"hierarchy": map[string]bool{"enabled": false},
		"page":      page,
	}
	var out struct {
		Total int `json:"total"`
		Rows  []struct {
			Issue Issue `json:"issue"`
		} `json:"rows"`
		NextCursor *string `json:"next_cursor"`
	}
	const route = "/api/issues/table/rows"
	cl := c.ws(http.MethodPost, route, route, bearer, workspace)
	cl.read = true
	if err := c.send(ctx, cl, in, &out); err != nil {
		return TablePage{}, err
	}
	p := TablePage{Total: out.Total, Issues: make([]Issue, 0, len(out.Rows))}
	for _, r := range out.Rows {
		p.Issues = append(p.Issues, r.Issue)
	}
	if out.NextCursor != nil {
		p.NextCursor = *out.NextCursor
	}
	return p, nil
}

// IssueTableFacets counts the issues of the table by each kind (status,
// assignee, creator or project), and gives the total. A facet does not apply its own
// filter (issue_table_facets.go:44-100).
func (c *Client) IssueTableFacets(ctx context.Context, bearer, workspace string, q TableQuery, kinds ...string) (Facets, error) {
	facets := make([]map[string]string, 0, len(kinds))
	for _, k := range kinds {
		facets = append(facets, map[string]string{"kind": k})
	}
	in := map[string]any{"query": q.spec(), "facets": facets, "include_total": true}
	var out struct {
		Total  int `json:"total"`
		Facets []struct {
			Kind   string `json:"kind"`
			Values []struct {
				Key   string `json:"key"`
				Count int    `json:"count"`
			} `json:"values"`
		} `json:"facets"`
	}
	const route = "/api/issues/table/facets"
	cl := c.ws(http.MethodPost, route, route, bearer, workspace)
	cl.read = true
	if err := c.send(ctx, cl, in, &out); err != nil {
		return Facets{}, err
	}
	f := Facets{Total: out.Total}
	for _, fc := range out.Facets {
		values := make([]FacetCount, 0, len(fc.Values))
		for _, v := range fc.Values {
			values = append(values, FacetCount{Key: v.Key, Count: v.Count})
		}
		switch fc.Kind {
		case "status":
			f.Status = values
		case "assignee":
			f.Assignee = values
		case "creator":
			f.Creator = values
		case "project":
			f.Project = values
		}
	}
	return f, nil
}

// IssueStatuses returns the status catalog of the workspace, with the
// archived statuses: issues can still have them (issue_status.sql:134-145).
func (c *Client) IssueStatuses(ctx context.Context, bearer, workspace string) ([]IssueStatus, error) {
	var out struct {
		Statuses []IssueStatus `json:"statuses"`
	}
	const route = "/api/issue-statuses"
	err := c.send(ctx, c.ws(http.MethodGet, route, route+"?include_archived=true", bearer, workspace), nil, &out)
	return out.Statuses, err
}
