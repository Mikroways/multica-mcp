package tools_test

import (
	"bytes"
	"context"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/Mikroways/multica-mcp/internal/linking"
	"github.com/Mikroways/multica-mcp/internal/linking/linkingtest"
	"github.com/Mikroways/multica-mcp/internal/multica"
	"github.com/Mikroways/multica-mcp/internal/tools"
)

const (
	busy     = "Probá de nuevo en un minuto." // a 429 of Multica
	busyUser = "Ya tenés 2 lecturas largas en curso. Esperá a que termine una y probá de nuevo."
	busyPod  = "El servicio está ocupado con otras lecturas largas. Probá de nuevo en un minuto."
)

// slowAPI is the real client, except that a search of "lento" and a read of
// the runs of an agent or a runtime, or of the token use, wait: the test says when each one ends, and how.
type slowAPI struct {
	tools.API
	started chan struct{} // one value per read that started
	finish  chan error    // ends one read
	stop    chan struct{} // ends all the reads, at the end of the test
	// With runs, the runs of an agent do not wait: the reads of their issues do.
	runs []multica.Run
	// agents counts the reads of the list of agents, that do not wait.
	agents atomic.Int32
}

func (s *slowAPI) Agents(ctx context.Context, bearer, ws string) ([]multica.Agent, error) {
	s.agents.Add(1)
	return s.API.Agents(ctx, bearer, ws)
}

func (s *slowAPI) wait(ctx context.Context) error {
	s.started <- struct{}{}
	select {
	case err := <-s.finish:
		return err
	case <-ctx.Done():
	case <-s.stop:
	}
	return &multica.APIError{Method: "GET", Path: "/x", Status: 503}
}

func (s *slowAPI) SearchIssues(ctx context.Context, bearer, ws string, f multica.SearchFilter) ([]multica.FoundIssue, error) {
	if f.Query != "lento" {
		return s.API.SearchIssues(ctx, bearer, ws, f)
	}
	return nil, s.wait(ctx)
}

func (s *slowAPI) AgentTasks(ctx context.Context, _, _, _ string, _ int, _ string, _ bool) (multica.RunPage, error) {
	if s.runs != nil {
		return multica.RunPage{Runs: s.runs}, nil
	}
	return multica.RunPage{}, s.wait(ctx)
}

func (s *slowAPI) RuntimeHours(ctx context.Context, _, _, _ string, _ int, _ string) ([]multica.HourRuns, error) {
	return nil, s.wait(ctx)
}

func (s *slowAPI) UsageDaily(ctx context.Context, _, _ string, _ int, _ string) (multica.UsageReport, error) {
	return multica.UsageReport{}, s.wait(ctx)
}

func (s *slowAPI) UsageByAgent(ctx context.Context, _, _ string, _ int, _ string) (multica.UsageReport, error) {
	return multica.UsageReport{}, s.wait(ctx)
}

func (s *slowAPI) GetIssue(ctx context.Context, bearer, ws, ref string) (multica.Issue, error) {
	if s.runs == nil {
		return s.API.GetIssue(ctx, bearer, ws, ref)
	}
	return multica.Issue{}, s.wait(ctx)
}

// syncBuffer is a log that the test reads while the server writes.
type syncBuffer struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (b *syncBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.b.Write(p)
}
func (b *syncBuffer) String() string { b.mu.Lock(); defer b.mu.Unlock(); return b.b.String() }

type longEnv struct {
	site  *site
	api   *slowAPI
	users []*env // each one with its own account, in the same workspace
	log   *syncBuffer
}

func newLongEnv(t *testing.T, users int) *longEnv {
	t.Helper()
	return newLongEnvWith(t, users, 0)
}

// newLongEnvWith is newLongEnv with Options.LongReadBudget.
func newLongEnvWith(t *testing.T, users int, budget time.Duration) *longEnv {
	t.Helper()
	le := linkingtest.New(t, slog.New(slog.DiscardHandler), func(c *linking.Config) { c.GlobalPerMinute = users })
	l := &longEnv{log: &syncBuffer{}, api: &slowAPI{API: le.Service.Multica().(tools.API),
		started: make(chan struct{}, 100), finish: make(chan error), stop: make(chan struct{})}}
	s := newSite(t, le, tools.Options{API: l.api, LongReadBudget: budget, Log: slog.New(slog.NewJSONHandler(l.log, nil))})
	l.site = s
	le.Fake.AddAgent("ws-1", "agent-1", "Ingeniero")
	le.Fake.AddRuntime("ws-1", "rt-1", "Laptop")
	for i := range users {
		email := fmt.Sprintf("user%d@example.com", i)
		le.Fake.AddUser(email, ws1)
		cs := s.connect(t, fmt.Sprintf("user-%d", i), func(c map[string]any) { c["email"] = email }, nil)
		linkEmail(t, cs, le.Fake, email)
		l.users = append(l.users, &env{cs: cs, fake: le.Fake})
	}
	t.Cleanup(func() { close(l.api.stop) })
	return l
}

// longCall is a long read in progress.
type longCall struct {
	cancel context.CancelFunc
	done   chan struct{}
}

var (
	slowSearch = &mcp.CallToolParams{Name: "buscar_issues", Arguments: map[string]any{"texto": "lento", "desde": dec7}}
	runHistory = &mcp.CallToolParams{Name: "historial_ejecuciones", Arguments: map[string]any{}}
	peopleUse  = &mcp.CallToolParams{Name: "uso_personas", Arguments: map[string]any{}}
	activity   = &mcp.CallToolParams{Name: "actividad_runtime", Arguments: map[string]any{}}
	tokenUse   = &mcp.CallToolParams{Name: "uso_runtime", Arguments: map[string]any{}}
	agentUse   = &mcp.CallToolParams{Name: "uso_runtime", Arguments: map[string]any{"agente": "Ingeniero"}}
	summary    = &mcp.CallToolParams{Name: "resumen_workspace", Arguments: map[string]any{}}

	longReads = []*mcp.CallToolParams{slowSearch, runHistory, peopleUse, activity, tokenUse, agentUse, summary}
)

// callName is the name of a subtest. Two calls need two names: Go adds "#01" to
// a repeated one, and SQLite cuts the path of the test database at the "#".
func callName(p *mcp.CallToolParams) string {
	if p == agentUse {
		return p.Name + " con agente"
	}
	return p.Name
}

// start starts a long read and waits until it reads from Multica.
func (l *longEnv) start(t *testing.T, e *env, p *mcp.CallToolParams) *longCall {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	c := &longCall{cancel: cancel, done: make(chan struct{})}
	go func() {
		defer close(c.done)
		_, _ = e.cs.CallTool(ctx, p)
	}()
	select {
	case <-l.api.started:
	case <-c.done:
		t.Fatalf("%s ended before its read", p.Name)
	case <-time.After(5 * time.Second):
		t.Fatalf("%s did not start", p.Name)
	}
	return c
}

// refused checks that the 6 tools answer at once with the text want, and that
// they do not read from Multica.
func (l *longEnv) refused(t *testing.T, e *env, want string) {
	t.Helper()
	for _, p := range longReads {
		ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		res, err := e.cs.CallTool(ctx, p)
		cancel()
		if err != nil {
			t.Fatalf("%s waits, want an answer at once: %v", p.Name, err)
		}
		if text := res.Content[0].(*mcp.TextContent).Text; !res.IsError || text != want {
			t.Errorf("%s: error %v, %q", p.Name, res.IsError, text)
		}
	}
	if n := len(l.api.started); n != 0 {
		t.Errorf("%d reads of Multica over the limit", n)
	}
}

// A user has 2 long reads at a time, of the 6 tools together. The short reads
// of that user, and the long reads of the others, go on.
func TestLongReadsPerUser(t *testing.T) {
	l := newLongEnv(t, 2)
	l.start(t, l.users[0], slowSearch)
	l.start(t, l.users[0], runHistory)
	l.refused(t, l.users[0], busyUser)
	if log := l.log.String(); !strings.Contains(log, `"reason":"long_read_limit"`) || strings.Contains(log, "lento") {
		t.Errorf("log %s", log)
	}

	for name, args := range map[string]map[string]any{
		"listar_issues": {}, "listar_agentes": {}, "buscar_issues": {"texto": "informe"},
	} {
		if text, isErr, _ := l.users[0].tool(t, name, args); isErr {
			t.Errorf("%s: %q", name, text)
		}
	}
	l.start(t, l.users[1], peopleUse)
	l.start(t, l.users[1], tokenUse)
	l.refused(t, l.users[1], busyUser)
}

// All the users together have 8 long reads at a time.
func TestLongReadsInTotal(t *testing.T) {
	l := newLongEnv(t, 5)
	for _, e := range l.users[:4] {
		l.start(t, e, slowSearch)
		l.start(t, e, runHistory)
	}
	l.refused(t, l.users[4], busyPod)
	if log := l.log.String(); !strings.Contains(log, `"reason":"long_read_limit"`) {
		t.Errorf("log %s", log)
	}
	l.api.finish <- nil
	waitForPlace(t, l, l.users[4])
}

// With the two limits reached, the answer is the one of the user: it says what
// the user can do.
func TestLongReadsUserLimitGoesFirst(t *testing.T) {
	l := newLongEnv(t, 4)
	for _, e := range l.users {
		l.start(t, e, slowSearch)
		l.start(t, e, runHistory)
	}
	l.refused(t, l.users[0], busyUser)
}

// The 6 tools say the limit in the description, and no other tool does. A
// search is a long read only with dates.
func TestLongReadsInTheDescriptions(t *testing.T) {
	const notice = "Es una lectura larga: no llames más de 2 lecturas largas a la vez."
	want := map[string]string{
		"buscar_issues": "Con fechas es una lectura larga: no llames más de 2 lecturas largas a la vez.",
	}
	for _, p := range longReads {
		if want[p.Name] == "" {
			want[p.Name] = notice
		}
	}
	res, err := newIssueEnv(t, mode{}).cs.ListTools(t.Context(), nil)
	if err != nil {
		t.Fatal(err)
	}
	found := 0
	for _, tool := range res.Tools {
		text, long := want[tool.Name]
		switch {
		case long:
			found++
			if !strings.Contains(tool.Description, text) {
				t.Errorf("%s: no notice of the limit: %q", tool.Name, tool.Description)
			}
		case strings.Contains(tool.Description, "lectura larga"):
			t.Errorf("%s is not a long read: %q", tool.Name, tool.Description)
		}
	}
	if found != 6 {
		t.Errorf("%d tools with long reads, want 6", found)
	}
}

// waitForPlace waits until the user can start a long read. A canceled call
// gives its place back after the client stops waiting.
func waitForPlace(t *testing.T, l *longEnv, e *env) {
	t.Helper()
	for end := time.Now().Add(5 * time.Second); time.Now().Before(end); time.Sleep(10 * time.Millisecond) {
		refused := make(chan struct{})
		go func() {
			defer close(refused)
			_, _ = e.cs.CallTool(context.Background(), slowSearch)
		}()
		select {
		case <-l.api.started:
			return
		case <-refused:
		}
	}
	t.Fatal("the place is not free")
}

// A long read gives its place back, and only its own, however it ends.
func TestLongReadsGiveThePlaceBack(t *testing.T) {
	for _, p := range longReads {
		for name, end := range map[string]func(l *longEnv, c *longCall){
			"al terminar": func(l *longEnv, _ *longCall) { l.api.finish <- nil },
			"con error": func(l *longEnv, _ *longCall) {
				l.api.finish <- &multica.APIError{Method: "GET", Path: "/x", Status: 500}
			},
			"con cancelación": func(_ *longEnv, c *longCall) { c.cancel() },
		} {
			t.Run(callName(p)+"/"+name, func(t *testing.T) {
				l := newLongEnv(t, 1)
				l.start(t, l.users[0], p)
				last := l.start(t, l.users[0], p)
				l.refused(t, l.users[0], busyUser)
				end(l, last)
				waitForPlace(t, l, l.users[0])
				l.refused(t, l.users[0], busyUser) // one place, not 2
			})
		}
	}
}

// A call that ends in a question before its reads gives the place back.
func TestLongReadsQuestionGivesThePlaceBack(t *testing.T) {
	l := newLongEnv(t, 1)
	for range 3 {
		for tool, args := range map[string]map[string]any{
			"buscar_issues":         {"texto": "lento", "desde": dec7, "proyecto": "no existe"},
			"historial_ejecuciones": {"agente": "no existe"},
			"uso_runtime":           {"agente": "no existe"},
		} {
			if text, isErr, _ := l.users[0].tool(t, tool, args); isErr {
				t.Fatalf("%s: %q", tool, text)
			}
		}
	}
}

// The list of agents of a workspace can be 1 MB: over the limit, a long read
// with an agent does not read it.
func TestLongReadsOverTheLimitDoNotReadTheAgents(t *testing.T) {
	l := newLongEnv(t, 1)
	e := l.users[0]
	l.start(t, e, tokenUse)
	l.start(t, e, tokenUse)
	for _, tool := range []string{"uso_runtime", "historial_ejecuciones"} {
		for _, agent := range []string{"Ingeniero", "privados"} {
			before := l.api.agents.Load()
			if text, isErr, _ := e.tool(t, tool, map[string]any{"agente": agent}); !isErr || text != busyUser {
				t.Errorf("%s of %s: error %v, %q", tool, agent, isErr, text)
			}
			if n := l.api.agents.Load() - before; n != 0 {
				t.Errorf("%s of %s: %d reads of the agents over the limit", tool, agent, n)
			}
		}
	}
}

const (
	slowRuns     = "La lectura tardó más de un minuto y la corté. Pedí un rango más corto o un solo agente."
	slowUse      = "La lectura tardó más de un minuto y la corté. Pedí un rango más corto o más reciente."
	slowActivity = "La lectura tardó más de un minuto y la corté. Pedí menos días."
	slowSearches = "La búsqueda tardó más de un minuto y la corté. Probá con un texto más preciso o con un proyecto."
)

// A long read that takes too long ends with its own error, not with a part of
// the data, and gives the place back.
func TestLongReadsTimeLimit(t *testing.T) {
	for name, tc := range map[string]struct {
		call *mcp.CallToolParams
		runs []multica.Run
		want string
	}{
		"buscar_issues":         {call: slowSearch, want: slowSearches},
		"historial_ejecuciones": {call: runHistory, want: slowRuns},
		"uso_personas":          {call: peopleUse, want: slowUse},
		"actividad_runtime":     {call: activity, want: slowActivity},
		"uso_runtime":           {call: tokenUse, want: slowActivity},
		"resumen_workspace":     {call: summary, want: slowActivity},
		// The runs are complete, but not the identifiers of their issues.
		"historial_ejecuciones/issues": {call: runHistory, want: slowRuns, runs: []multica.Run{
			{ID: "r-1", AgentID: "agent-1", IssueID: "i-1", Status: "completed", CreatedAt: multica.Time{Time: time.Now().Add(-time.Hour)}}}},
	} {
		t.Run(name, func(t *testing.T) {
			l := newLongEnvWith(t, 1, 300*time.Millisecond)
			l.api.runs = tc.runs
			e := l.users[0]
			for range 3 { // more than the places of the user
				ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
				res, err := e.cs.CallTool(ctx, tc.call)
				cancel()
				if err != nil {
					t.Fatalf("no time limit: %v", err)
				}
				if text := res.Content[0].(*mcp.TextContent).Text; !res.IsError || text != tc.want {
					t.Fatalf("error %v, %q", res.IsError, text)
				}
				st, _ := res.StructuredContent.(map[string]any)
				if st["total"] == 1.0 || list(st, "issues")+list(st, "ejecuciones")+list(st, "personas")+list(st, "por_hora")+list(st, "por_dia")+list(st, "issues_por_estado") > 0 || st["agentes"] == 1.0 || st["resumen"] != nil && st["workspace_id"] != "" {
					t.Errorf("the error has a part of the data: %v", st)
				}
			}
			if log := l.log.String(); !strings.Contains(log, `"reason":"long_read_time"`) {
				t.Errorf("log %s", log)
			}
		})
	}
}

// cutter is a transport that the test can cut, as when the app closes: no
// message of the client reaches the server after that.
type cutter struct {
	http.Transport
	mu    sync.Mutex
	conns []net.Conn
	off   bool
}

func newCutter() *cutter {
	c := &cutter{}
	c.DialContext = func(ctx context.Context, network, addr string) (net.Conn, error) {
		conn, err := (&net.Dialer{}).DialContext(ctx, network, addr)
		c.mu.Lock()
		defer c.mu.Unlock()
		if err == nil && c.off {
			conn.Close()
			return nil, net.ErrClosed
		}
		if err == nil {
			c.conns = append(c.conns, conn)
		}
		return conn, err
	}
	return c
}

func (c *cutter) cut() {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.off = true
	for _, conn := range c.conns {
		conn.Close()
	}
}

// If the client goes away without a cancellation, the read goes on: the time
// limit gives the place back.
func TestLongReadsTimeLimitWithoutTheClient(t *testing.T) {
	for _, p := range longReads {
		t.Run(callName(p), func(t *testing.T) {
			l := newLongEnvWith(t, 1, 2*time.Second)
			c := newCutter()
			gone := &env{fake: l.users[0].fake, cs: l.site.connectVia(t, c, "user-0",
				func(c map[string]any) { c["email"] = "user0@example.com" }, nil)}
			l.start(t, gone, p)
			l.start(t, gone, p)
			c.cut()
			l.refused(t, l.users[0], busyUser) // the places are still taken
			waitForPlace(t, l, l.users[0])
		})
	}
}
