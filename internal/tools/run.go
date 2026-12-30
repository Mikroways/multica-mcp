package tools

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/google/jsonschema-go/jsonschema"
	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/Mikroways/multica-mcp/internal/multica"
	"github.com/Mikroways/multica-mcp/internal/oauth"
)

// API is the part of the Multica API that the issue tools use.
type API interface {
	Me(ctx context.Context, bearer string) (multica.User, error)
	ListWorkspaces(ctx context.Context, bearer string) ([]multica.Workspace, error)
	ListIssues(ctx context.Context, bearer, workspace string, f multica.IssueFilter) (multica.IssueList, error)
	SearchIssues(ctx context.Context, bearer, workspace string, f multica.SearchFilter) ([]multica.FoundIssue, error)
	GetIssue(ctx context.Context, bearer, workspace, ref string) (multica.Issue, error)
	LatestComments(ctx context.Context, bearer, workspace, issueID string, n int, from time.Time) ([]multica.Comment, bool, error)
	CommentAuthors(ctx context.Context, bearer, workspace, issueID string, from time.Time) ([]multica.CommentAuthor, bool, error)
	CreateIssue(ctx context.Context, bearer, workspace string, in multica.NewIssue) (multica.Issue, error)
	AssignIssue(ctx context.Context, bearer, workspace, issueID, assigneeType, assigneeID string) (multica.Issue, *multica.Outcome, error)
	AddComment(ctx context.Context, bearer, workspace, issueID, content, key string) (multica.Comment, []multica.Outcome, error)
	PreviewTrigger(ctx context.Context, bearer, workspace string, in multica.TriggerPreview) ([]string, error)
	PreviewComment(ctx context.Context, bearer, workspace, issueID, content string) ([]multica.PreviewAgent, error)
	ActiveTasks(ctx context.Context, bearer, workspace, issueID string) ([]multica.Task, error)
	TaskRuns(ctx context.Context, bearer, workspace, issueID string) ([]multica.Task, error)
	WorkingAgents(ctx context.Context, bearer, workspace string) ([]multica.WorkingAgent, error)
	ChildProgress(ctx context.Context, bearer, workspace string) (map[string]multica.Progress, error)
	Members(ctx context.Context, bearer, workspace string) ([]multica.Member, error)
	Agents(ctx context.Context, bearer, workspace string) ([]multica.Agent, error)
	AllAgents(ctx context.Context, bearer, workspace string) ([]multica.Agent, error)
	Squads(ctx context.Context, bearer, workspace string) ([]multica.Squad, error)
	Projects(ctx context.Context, bearer, workspace string) ([]multica.Project, error)
	ProjectPage(ctx context.Context, bearer, workspace string, limit, offset int) (multica.ProjectList, error)
	ProjectStatusCounts(ctx context.Context, bearer, workspace string, projectIDs []string) (map[string][]multica.FacetCount, error)
	IssueTableRows(ctx context.Context, bearer, workspace string, q multica.TableQuery, limit int, cursor string) (multica.TablePage, error)
	IssueTableFacets(ctx context.Context, bearer, workspace string, q multica.TableQuery, kinds ...string) (multica.Facets, error)
	IssueStatuses(ctx context.Context, bearer, workspace string) ([]multica.IssueStatus, error)
	Runtimes(ctx context.Context, bearer, workspace string) ([]multica.Runtime, error)
	Autopilots(ctx context.Context, bearer, workspace string) ([]multica.Autopilot, error)
	AutopilotSchedules(ctx context.Context, bearer, workspace, id string) ([]multica.Schedule, error)
	RunsDaily(ctx context.Context, bearer, workspace string, days int, tz string) (multica.RunsReport, error)
	UsageDaily(ctx context.Context, bearer, workspace string, days int, tz string) (multica.UsageReport, error)
	UsageByAgent(ctx context.Context, bearer, workspace string, days int, tz string) (multica.UsageReport, error)
	RuntimeHours(ctx context.Context, bearer, workspace, runtimeID string, days int, tz string) ([]multica.HourRuns, error)
	AgentTasks(ctx context.Context, bearer, workspace, agentID string, limit int, before string, tokens bool) (multica.RunPage, error)
}

// lastWorkspace keeps the last workspace that each user used.
// It lives in memory: after a restart, a user with more than one workspace
// says the workspace again.
type lastWorkspace struct {
	mu sync.Mutex
	m  map[string]string // oauth.UserID -> workspace ID
}

func (l *lastWorkspace) get(user string) string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.m[user]
}

func (l *lastWorkspace) set(user, ws string) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.m == nil {
		l.m = map[string]string{}
	}
	if len(l.m) >= 100000 {
		clear(l.m)
	}
	l.m[user] = ws
}

// call holds the data of one tool call with a linked account.
type call struct {
	id  oauth.Identity
	req *mcp.CallToolRequest
	pat string
	ws  multica.Workspace
	api API
	// place is the place of the call in handlers.places.
	place *place

	agents   []multica.Agent
	members  []multica.Member
	squads   []multica.Squad
	projects []multica.Project
	statuses []multica.IssueStatus

	// The first error of each directory. A later lookup of a name in the
	// same call does not read again: one failed read per call, not one per
	// issue. A lookup that resolves a name of the user still reads again.
	agentsErr, membersErr, squadsErr, projectsErr, statusesErr error
}

// forget drops the lists of the workspace: a later lookup reads them again.
func (c *call) forget() {
	c.agents, c.members, c.squads, c.projects, c.statuses = nil, nil, nil, nil, nil
}

func (c *call) user() string { return oauth.UserID(c.id.Issuer, c.id.Subject) }

// ask is a question to the user (for example, which workspace). It is not an
// error, and the tool does not run.
type ask struct{ res *mcp.CallToolResult }

func (a *ask) Error() string { return "tools: question to the user" }

// question returns an ask with a sentence and, after the fixed line of
// Multica content, up to maxItems names.
func question(sentence string, names []string) *ask {
	return questionMore(sentence, names, "\ny %d más.")
}

// questionWith returns an ask with a sentence of the server and, after the
// fixed line of Multica content, one value of Multica: "label: value.".
func questionWith(sentence, label, value string) *ask {
	return &ask{res: plain(sentence + "\n" + untrustedHeader + "\n" + label + ": " + clean(value) + ".")}
}

// moreWorkspaces is the last line of a question with more than maxItems
// workspaces: listar_workspaces shows the rest.
const moreWorkspaces = "\nHay %d más. Pedí la página 2 de tus workspaces."

// questionMore is question with the format of the last line when there are
// more than maxItems names. The format takes the number of other names.
func questionMore(sentence string, names []string, more string) *ask {
	var b strings.Builder
	b.WriteString(sentence)
	if len(names) > 0 {
		b.WriteString("\n" + untrustedHeader)
		for i, n := range names {
			if i == maxItems {
				fmt.Fprintf(&b, more, len(names)-maxItems)
				break
			}
			b.WriteString("\n- " + clean(n))
		}
	}
	return &ask{res: plain(b.String())}
}

// toolFunc is a tool with a linked account. It returns the text result; errors
// of Multica become short messages.
type toolFunc func(ctx context.Context, c *call) (*mcp.CallToolResult, error)

// callKind says which limits a tool call has.
type callKind int

const (
	kindShortRead callKind = iota // a place of callPlaces, with a time limit
	kindWrite                     // a place of callPlaces
	kindLongRead                  // no place here: the tool calls handlers.longRead
)

// run runs fn, a short read, with the PAT of the user and the chosen workspace.
func (h *handlers) run(ctx context.Context, req *mcp.CallToolRequest, tool, wsIn string, fn toolFunc) (*mcp.CallToolResult, error) {
	return h.runKind(ctx, req, kindShortRead, tool, wsIn, fn)
}

// withPAT is linking.Service.WithPAT with the limits of kind. With no place,
// the error is errUserCalls or errAllCalls.
func (h *handlers) withPAT(ctx context.Context, id oauth.Identity, kind callKind,
	fn func(ctx context.Context, pat string, pl *place) error) error {
	pl := &place{user: oauth.UserID(id.Issuer, id.Subject), wait: h.callWait}
	if kind != kindLongRead {
		pl.all = &h.places
	}
	if err := pl.take(ctx); err != nil {
		return err
	}
	defer pl.free()
	if kind == kindShortRead {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, h.callBudget)
		defer cancel()
	}
	return h.links.WithPAT(ctx, id, func(ctx context.Context, pat string) error { return fn(ctx, pat, pl) })
}

// runKind is run for a call of any kind.
func (h *handlers) runKind(ctx context.Context, req *mcp.CallToolRequest, kind callKind, tool, wsIn string, fn toolFunc) (*mcp.CallToolResult, error) {
	id, err := identity(req)
	if err != nil {
		return nil, err
	}
	var res *mcp.CallToolResult
	err = h.withPAT(ctx, id, kind, func(ctx context.Context, pat string, pl *place) error {
		wss, err := h.api.ListWorkspaces(ctx, pat)
		if err != nil {
			return err
		}
		c := &call{id: id, req: req, pat: pat, api: h.api, place: pl}
		if c.ws, err = h.pickWorkspace(c.user(), wss, wsIn); err != nil {
			return err
		}
		res, err = fn(ctx, c)
		if err == nil {
			h.last.set(c.user(), c.ws.ID)
		}
		return err
	})
	var q *ask
	switch {
	case errors.As(err, &q):
		return q.res, nil
	case err != nil:
		h.logError(tool, id, err)
		return failure(err), nil
	}
	return res, nil
}

// logError logs a failed tool call: tool, sub and, for Multica, the method,
// the route without IDs and the status. Never the error text.
func (h *handlers) logError(tool string, id oauth.Identity, err error) {
	attrs := []any{slog.String("tool", tool), slog.String("sub", id.Subject)}
	var ae *multica.APIError
	var lt *longReadTimeout
	switch {
	case errors.As(err, &lt):
		attrs = append(attrs, slog.String("reason", "long_read_time"))
	case errors.As(err, &ae):
		attrs = append(attrs, slog.String("multica_method", ae.Method), slog.String("multica_route", ae.Path),
			slog.Int("multica_status", ae.Status))
		if ae.Code != "" {
			attrs = append(attrs, slog.String("multica_code", ae.Code))
		}
	case errors.Is(err, errUserLongReads), errors.Is(err, errAllLongReads):
		attrs = append(attrs, slog.String("reason", "long_read_limit"))
	case errors.Is(err, errUserCalls), errors.Is(err, errAllCalls):
		attrs = append(attrs, slog.String("reason", "call_limit"))
	case errors.Is(err, errCronTime):
		attrs = append(attrs, slog.String("reason", "cron_time"))
	case multica.IsUnavailable(err):
		attrs = append(attrs, slog.String("reason", "multica_unavailable"))
	default:
		attrs = append(attrs, slog.String("reason", "other"))
	}
	h.log.Warn("tool error", attrs...)
}

// pickWorkspace chooses the workspace: the one that the user
// says, the only one, or the last one used. Otherwise it asks.
func (h *handlers) pickWorkspace(user string, wss []multica.Workspace, in string) (multica.Workspace, error) {
	names := make([]string, 0, len(wss))
	for _, w := range wss {
		names = append(names, w.Name)
	}
	if in = strings.TrimSpace(in); in != "" {
		for _, w := range wss {
			if strings.EqualFold(w.Slug, in) || strings.EqualFold(w.ID, in) {
				return w, nil
			}
		}
		cands := make([]candidate, 0, len(wss))
		for _, w := range wss {
			cands = append(cands, candidate{ID: w.ID, Name: w.Name, Kind: "workspace"})
		}
		got, matches, err := matchName(in, cands)
		switch {
		case errors.Is(err, errAmbiguous):
			return multica.Workspace{}, question("Hay varios workspaces con ese nombre. Decí cuál.", candNames(matches))
		case err != nil:
			return multica.Workspace{}, questionMore("No encontré ese workspace. Tus workspaces:", names, moreWorkspaces)
		}
		for _, w := range wss {
			if w.ID == got.ID {
				return w, nil
			}
		}
	}
	switch len(wss) {
	case 0:
		return multica.Workspace{}, question("No tenés workspaces en Multica.", nil)
	case 1:
		return wss[0], nil
	}
	if last := h.last.get(user); last != "" {
		for _, w := range wss {
			if w.ID == last {
				return w, nil
			}
		}
	}
	return multica.Workspace{}, questionMore(fmt.Sprintf("Tenés %d workspaces. Decí cuál.", len(wss)), names, moreWorkspaces)
}

// candNames returns the names of cs for a question. A repeated name also has
// the type and the ID: the user cannot tell the candidates apart without
// them, and matchName accepts the ID.
func candNames(cs []candidate) []string {
	seen := map[string]int{}
	for _, c := range cs {
		seen[fold(c.Name)]++
	}
	out := make([]string, 0, len(cs))
	for _, c := range cs {
		name := c.Name
		if seen[fold(name)] > 1 {
			mark := " (id " + c.ID + ")"
			if c.Type != "" {
				mark = " (" + c.Type + ", id " + c.ID + ")"
			}
			// The question cuts a line at maxLine characters: the ID must fit.
			name = cleanN(name, max(1, maxLine-utf8.RuneCountInString(mark))) + mark
		}
		out = append(out, name)
	}
	return out
}

// loadAgents reads the agents of the workspace once per call.
func (c *call) loadAgents(ctx context.Context) error {
	if c.agents != nil {
		return nil
	}
	a, err := c.api.Agents(ctx, c.pat, c.ws.ID)
	if err != nil {
		return err // not cached: the next lookup tries again
	}
	if a == nil {
		a = []multica.Agent{}
	}
	c.agents = a
	return nil
}

func (c *call) loadMembers(ctx context.Context) error {
	if c.members != nil {
		return nil
	}
	m, err := c.api.Members(ctx, c.pat, c.ws.ID)
	if err != nil {
		return err // not cached: the next lookup tries again
	}
	if m == nil {
		m = []multica.Member{}
	}
	c.members = m
	return nil
}

func (c *call) loadSquads(ctx context.Context) error {
	if c.squads != nil {
		return nil
	}
	s, err := c.api.Squads(ctx, c.pat, c.ws.ID)
	if err != nil {
		return err // not cached: the next lookup tries again
	}
	if s == nil {
		s = []multica.Squad{}
	}
	c.squads = s
	return nil
}

// agentName returns the name of an agent ID, or "un agente".
func (c *call) agentName(ctx context.Context, id string) string {
	if once(ctx, &c.agentsErr, c.loadAgents) == nil {
		for _, a := range c.agents {
			if a.ID == id {
				return a.Name
			}
		}
	}
	return "un agente"
}

// assigneeName returns the name of a member, agent or squad.
func (c *call) assigneeName(ctx context.Context, typ, id string) string {
	switch typ {
	case "agent":
		return c.agentName(ctx, id)
	case "member":
		if once(ctx, &c.membersErr, c.loadMembers) == nil {
			for _, m := range c.members {
				if m.UserID == id {
					return string(m.Name)
				}
			}
		}
		return "una persona"
	case "squad":
		if once(ctx, &c.squadsErr, c.loadSquads) == nil {
			for _, s := range c.squads {
				if s.ID == id {
					return s.Name
				}
			}
		}
		return "un squad"
	}
	return "nadie"
}

// me are the words for "me" in an assignee filter.
var me = map[string]bool{"yo": true, "mi": true, "me": true, "mio": true, "mis": true, "mios": true}

// resolveAssignee resolves a name to a member, an agent or a squad of kinds.
func (c *call) resolveAssignee(ctx context.Context, in string, kinds ...string) (candidate, error) {
	if me[fold(in)] && containsKind(kinds, "member") {
		u, err := c.api.Me(ctx, c.pat)
		if err != nil {
			return candidate{}, err
		}
		return candidate{ID: u.ID, Name: u.Name, Kind: "member"}, nil
	}
	var cands []candidate
	for _, k := range kinds {
		switch k {
		case "member":
			if err := c.loadMembers(ctx); err != nil {
				return candidate{}, err
			}
			for _, m := range c.members {
				cands = append(cands, candidate{ID: m.UserID, Name: string(m.Name), Kind: k, Type: memberType(m)})
			}
		case "agent":
			if err := c.loadAgents(ctx); err != nil {
				return candidate{}, err
			}
			for _, a := range c.agents {
				cands = append(cands, candidate{ID: a.ID, Name: a.Name, Kind: k, Type: assigneeKind[k]})
			}
		case "squad":
			if err := c.loadSquads(ctx); err != nil {
				return candidate{}, err
			}
			for _, s := range c.squads {
				cands = append(cands, candidate{ID: s.ID, Name: s.Name, Kind: k, Type: assigneeKind[k]})
			}
		}
	}
	got, matches, err := matchName(in, cands)
	switch {
	case errors.Is(err, errAmbiguous):
		return candidate{}, question("Hay varios con ese nombre. Decí cuál.", candNames(matches))
	case err != nil:
		return candidate{}, question("No encontré a nadie con ese nombre en este workspace.", nil)
	}
	return got, nil
}

func containsKind(kinds []string, k string) bool {
	for _, x := range kinds {
		if x == k {
			return true
		}
	}
	return false
}

// loadProjects reads the projects of the workspace once per call.
func (c *call) loadProjects(ctx context.Context) error {
	if c.projects != nil {
		return nil
	}
	p, err := c.api.Projects(ctx, c.pat, c.ws.ID)
	if err != nil {
		return err
	}
	if p == nil {
		p = []multica.Project{}
	}
	c.projects = p
	return nil
}

// resolveProject resolves a project name.
func (c *call) resolveProject(ctx context.Context, in string) (candidate, error) {
	if err := c.loadProjects(ctx); err != nil {
		return candidate{}, err
	}
	cands := make([]candidate, 0, len(c.projects))
	for _, p := range c.projects {
		cands = append(cands, candidate{ID: p.ID, Name: p.Title, Kind: "project"})
	}
	got, matches, err := matchName(in, cands)
	switch {
	case errors.Is(err, errAmbiguous):
		return candidate{}, question("Hay varios proyectos con ese nombre. Decí cuál.", candNames(matches))
	case err != nil:
		return candidate{}, question("No encontré ese proyecto en este workspace.", nil)
	}
	return got, nil
}

// getIssue reads an issue by the reference that the user says.
func (c *call) getIssue(ctx context.Context, in string) (multica.Issue, error) {
	ref, ok := issueRef(in, c.ws.IssuePrefix)
	if !ok {
		if c.ws.IssuePrefix == "" {
			return multica.Issue{}, question("No entendí el issue. Decilo como PREFIJO-123.", nil)
		}
		return multica.Issue{}, questionWith("No entendí el issue. Decilo como en este ejemplo.", "Ejemplo", c.ws.IssuePrefix+"-123")
	}
	is, err := c.api.GetIssue(ctx, c.pat, c.ws.ID, ref)
	if multica.StatusOf(err) == 404 {
		// ref can carry the issue prefix of the workspace: text of Multica.
		return multica.Issue{}, questionWith("No encontré ese issue en este workspace.", "Issue", ref)
	}
	return is, err
}

// inputSchema returns the input schema of In. Without the signed mode it removes
// the "confirmacion" property: the model does not see it.
func inputSchema[In any](withConfirmation bool) *jsonschema.Schema {
	s, err := jsonschema.For[In](nil)
	if err != nil {
		panic(err)
	}
	if !withConfirmation {
		delete(s.Properties, "confirmacion")
		s.Required = slicesDelete(s.Required, "confirmacion")
	}
	return s
}

func slicesDelete(xs []string, x string) []string {
	out := xs[:0]
	for _, v := range xs {
		if v != x {
			out = append(out, v)
		}
	}
	return out
}

// unnamedProject is the name of projectName when it does not find the project.
const unnamedProject = "un proyecto"

// projectName returns the name of a project ID, or unnamedProject (for
// example, an archived project).
func (c *call) projectName(ctx context.Context, id string) string {
	if once(ctx, &c.projectsErr, c.loadProjects) == nil {
		for _, p := range c.projects {
			if p.ID == id {
				return p.Title
			}
		}
	}
	return unnamedProject
}

// assigneeKind is the type of an assignee in words.
var assigneeKind = map[string]string{"member": "persona", "agent": "agente", "squad": "squad"}

// memberType is the type of a member in words. A guest is a person from
// outside the workspace.
func memberType(m multica.Member) string {
	if m.Role == "guest" {
		return "invitado"
	}
	return assigneeKind["member"]
}

// loadStatuses reads the status catalog of the workspace once per call.
func (c *call) loadStatuses(ctx context.Context) error {
	if c.statuses != nil {
		return nil
	}
	st, err := c.api.IssueStatuses(ctx, c.pat, c.ws.ID)
	if err != nil {
		return err
	}
	if st == nil {
		st = []multica.IssueStatus{}
	}
	c.statuses = st
	return nil
}

// statusCategory maps a category of the catalog to the lifecycle category.
// Multica v0.14.3 sends the seven-value behavior; a newer one can send the
// lifecycle category (server/internal/issuestatus/issuestatus.go:153-166).
var statusCategory = map[string]string{
	"backlog": "unstarted", "todo": "unstarted", "unstarted": "unstarted",
	"in_progress": "started", "in_review": "started", "blocked": "started", "started": "started",
	"done": "done", "cancelled": "closed", "closed": "closed",
}

// builtInStatuses are the seven statuses of every workspace, in order.
var builtInStatuses = []string{"backlog", "todo", "in_progress", "in_review", "blocked", "done", "cancelled"}

// expandCategories returns the status keys of the categories, like the
// status_categories filter of GET /api/issues (issuestatus.ExpandCategories):
// the built-in statuses and the custom ones of the catalog, also archived.
func (c *call) expandCategories(ctx context.Context, categories []string) ([]string, error) {
	if err := c.loadStatuses(ctx); err != nil {
		return nil, err
	}
	want := map[string]bool{}
	for _, cat := range categories {
		want[cat] = true
	}
	seen := map[string]bool{}
	var keys []string
	add := func(k string) {
		if !seen[k] {
			seen[k] = true
			keys = append(keys, k)
		}
	}
	for _, k := range builtInStatuses {
		if want[statusCategory[k]] {
			add(k)
		}
	}
	for _, st := range c.statuses {
		if want[statusCategory[st.Category]] && st.Key != "" {
			add(st.Key)
		}
	}
	return keys, nil
}

// statusName returns the status in words: the built-in words, or the name
// of the catalog for a custom status.
func (c *call) statusName(ctx context.Context, key string) string {
	if t, ok := statusText[key]; ok {
		return t
	}
	if once(ctx, &c.statusesErr, c.loadStatuses) == nil {
		for _, st := range c.statuses {
			if st.Key == key && st.Name != "" {
				return st.Name
			}
		}
	}
	return key
}

// once runs load for a name lookup. After a first error in the call, it
// returns that error and does not read again.
func once(ctx context.Context, failed *error, load func(context.Context) error) error {
	if *failed != nil {
		return *failed
	}
	if err := load(ctx); err != nil {
		*failed = err
		return err
	}
	return nil
}
