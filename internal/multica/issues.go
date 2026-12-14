package multica

import (
	"context"
	"net/http"
	"net/url"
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
	AuthorType string `json:"author_type"`
	AuthorID   string `json:"author_id"`
	Content    string `json:"content"`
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

// Member is a member of a workspace. UserID is the assignee ID of a member.
type Member struct {
	UserID string `json:"user_id"`
	Name   string `json:"name"`
}

// Agent is an agent of a workspace (not archived).
type Agent struct {
	ID   string `json:"id"`
	Name string `json:"name"`
}

// Squad is a squad of a workspace. Multica starts its leader.
type Squad struct {
	ID       string `json:"id"`
	Name     string `json:"name"`
	LeaderID string `json:"leader_id"`
}

// Project is a project of a workspace.
type Project struct {
	ID    string `json:"id"`
	Title string `json:"title"`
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

// ListComments returns the last n comments of an issue, in short form (summary=true).
func (c *Client) ListComments(ctx context.Context, bearer, workspace, issueID string, n int) ([]Comment, error) {
	var out []Comment
	path := "/api/issues/" + esc(issueID) + "/comments?summary=true&recent=" + strconv.Itoa(n)
	err := c.send(ctx, c.ws(http.MethodGet, "/api/issues/{id}/comments", path, bearer, workspace), nil, &out)
	return out, err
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

// Members returns the members of a workspace.
func (c *Client) Members(ctx context.Context, bearer, workspace string) ([]Member, error) {
	var out []Member
	err := c.send(ctx, c.ws(http.MethodGet, "/api/workspaces/{id}/members",
		"/api/workspaces/"+esc(workspace)+"/members", bearer, workspace), nil, &out)
	return out, err
}

// Agents returns the agents of a workspace that are not archived.
func (c *Client) Agents(ctx context.Context, bearer, workspace string) ([]Agent, error) {
	var out []Agent
	err := c.send(ctx, c.ws(http.MethodGet, "/api/agents", "/api/agents?workspace_id="+url.QueryEscape(workspace),
		bearer, workspace), nil, &out)
	return out, err
}

// Squads returns the squads of a workspace that are not archived.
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
