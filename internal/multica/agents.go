package multica

import (
	"context"
	"net/http"
	"net/url"
	"strconv"
)

// Endpoints of the agent tools, as in Multica v0.14.3 (also v0.19.0).
// The structs of this file are allow-lists: they read only the fields that
// the tools show. A run of Multica also has remote_mcp_daemon_token,
// workspace_context, auth_token, the trigger comment, the chat message, the
// result and emails (agent.go:402-692): the client never reads them.

// Runtime is one element of GET /api/runtimes. Name is the custom name, or
// the name of the daemon (runtime.go:28-58). Multica also sends the machine
// (device_info, metadata), the daemon_id and the launch_header: the client
// does not read them.
type Runtime struct {
	ID         string
	Name       string
	OwnerID    string // a user ID; null is ""
	Mode       string // local or cloud
	Status     string // online or offline
	LastSeenAt Time
}

// Person is a user in the attribution of a run. Multica also sends the email
// and the avatar: the client does not read them.
type Person struct {
	ID   string     `json:"id"`
	Name PersonName `json:"name"`
}

// Attribution is the human behind a run (agent.go:661-692).
// Source is direct_human, comment_source, delegation, trigger_owner,
// rule_owner, owner_fallback, backfill or unattributed. Initiator is the
// accountable human; Originator is the human who authorized the run (nil for
// rule_owner; the creator of the trigger for trigger_owner).
type Attribution struct {
	Source     string    `json:"source"`
	Initiator  *Person   `json:"initiator"`
	Originator *Person   `json:"originator"`
	Evidence   *Evidence `json:"evidence"`
	// DelegatedFrom is the ID of the run whose originator this one copied, or "".
	DelegatedFrom string `json:"delegated_from_task_id"`
}

// Evidence is the direct cause of a run. Kind is, for example, comment,
// issue_assignment, autopilot_run or issue_wakeup.
type Evidence struct {
	Kind string `json:"kind"`
}

// Usage is the token use of a run for one model.
type Usage struct {
	Model            string `json:"model"`
	InputTokens      int64  `json:"input_tokens"`
	OutputTokens     int64  `json:"output_tokens"`
	CacheReadTokens  int64  `json:"cache_read_tokens"`
	CacheWriteTokens int64  `json:"cache_write_tokens"`
}

// Run is one run (task) of an agent. Status is queued, dispatched, running,
// waiting_local_directory, deferred, completed, failed or cancelled.
// Restricted marks a run on an issue of a project that the user cannot see:
// Multica sends no issue and no attribution (task_project_privacy.go:38-66).
type Run struct {
	ID            string       `json:"id"`
	AgentID       string       `json:"agent_id"`
	IssueID       string       `json:"issue_id"`
	ChatSessionID string       `json:"chat_session_id"`
	Status        string       `json:"status"`
	Restricted    bool         `json:"restricted"`
	CreatedAt     Time         `json:"created_at"`
	StartedAt     Time         `json:"started_at"`
	CompletedAt   Time         `json:"completed_at"`
	Attribution   *Attribution `json:"attribution"`
	Usage         []Usage      `json:"usage"`
}

// RunPage is one page of the runs of an agent, the most recent first (by
// created_at, then by ID). NextCursor is "" on the last page.
type RunPage struct {
	Runs       []Run
	NextCursor string
}

// nextTasksHeader carries the cursor of the next page (agent.go:3203-3205).
const nextTasksHeader = "X-Agent-Tasks-Next-Cursor"

// Runtimes returns the runtimes of a workspace that the user can see, the
// oldest first. An owner or admin also sees the private ones of other people.
func (c *Client) Runtimes(ctx context.Context, bearer, workspace string) ([]Runtime, error) {
	var raw []struct {
		ID         string  `json:"id"`
		Name       string  `json:"name"`
		CustomName *string `json:"custom_name"`
		OwnerID    string  `json:"owner_id"`
		Mode       string  `json:"runtime_mode"`
		Status     string  `json:"status"`
		LastSeenAt Time    `json:"last_seen_at"`
	}
	const route = "/api/runtimes"
	if err := c.send(ctx, c.ws(http.MethodGet, route, route, bearer, workspace), nil, &raw); err != nil {
		return nil, err
	}
	out := make([]Runtime, 0, len(raw))
	for _, r := range raw {
		name := r.Name
		if r.CustomName != nil && *r.CustomName != "" {
			name = *r.CustomName
		}
		out = append(out, Runtime{ID: r.ID, Name: name, OwnerID: r.OwnerID, Mode: r.Mode, Status: r.Status, LastSeenAt: r.LastSeenAt})
	}
	return out, nil
}

// AgentTasks returns one page of the runs of an agent. tokens asks for their
// token use too.
// limit is 1 to 200. before is "" for the first page, or a cursor of the
// form "<created_at RFC 3339>|<run ID>": the page has the runs before it.
// The order is global, so the cursor of one agent also applies to another.
// A private agent that the user cannot see answers 403 (agent.go:3221).
func (c *Client) AgentTasks(ctx context.Context, bearer, workspace, agentID string, limit int, before string, tokens bool) (RunPage, error) {
	q := url.Values{}
	if tokens {
		q.Set("include_usage", "true")
	}
	q.Set("limit", strconv.Itoa(limit))
	if before != "" {
		q.Set("before", before)
	}
	var out []Run
	var next string
	cl := c.ws(http.MethodGet, "/api/agents/{id}/tasks", "/api/agents/"+esc(agentID)+"/tasks?"+q.Encode(), bearer, workspace)
	cl.header, cl.headerOut = nextTasksHeader, &next
	if err := c.send(ctx, cl, nil, &out); err != nil {
		return RunPage{}, err
	}
	if out == nil {
		out = []Run{}
	}
	return RunPage{Runs: out, NextCursor: next}, nil
}
