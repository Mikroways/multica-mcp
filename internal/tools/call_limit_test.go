package tools_test

import (
	"context"
	"fmt"
	"log/slog"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/Mikroways/multica-mcp/internal/linking"
	"github.com/Mikroways/multica-mcp/internal/linking/linkingtest"
	"github.com/Mikroways/multica-mcp/internal/multica"
	"github.com/Mikroways/multica-mcp/internal/multica/multicatest"
	"github.com/Mikroways/multica-mcp/internal/tools"
)

const (
	fullUser = "Ya tenés 4 consultas en curso. Esperá a que termine una y probá de nuevo."
	fullPod  = "El servicio está ocupado con otras consultas. Probá de nuevo en un minuto."
)

// heldAPI is the real client. With hold, the first read of each call waits
// until the test ends it, or until its context ends.
type heldAPI struct {
	tools.API
	hold    atomic.Bool
	started chan struct{}
	finish  chan error
	stop    chan struct{}
	reads   atomic.Int64
}

func (a *heldAPI) ListWorkspaces(ctx context.Context, bearer string) ([]multica.Workspace, error) {
	a.reads.Add(1)
	if a.hold.Load() {
		a.started <- struct{}{}
		select {
		case err := <-a.finish:
			if err != nil {
				return nil, err
			}
		case <-ctx.Done():
			return nil, &multica.APIError{Method: "GET", Path: "/x", Status: 503}
		case <-a.stop:
			return nil, context.Canceled
		}
	}
	return a.API.ListWorkspaces(ctx, bearer)
}

type limitEnv struct {
	api   *heldAPI
	site  *site
	users []*env
	log   *syncBuffer
}

func newLimitEnv(t *testing.T, users int, opts tools.Options, elicit func(context.Context, *mcp.ElicitRequest) (*mcp.ElicitResult, error)) *limitEnv {
	t.Helper()
	le := linkingtest.New(t, discard(), func(c *linking.Config) { c.GlobalPerMinute = users })
	l := &limitEnv{log: &syncBuffer{}, api: &heldAPI{API: le.Service.Multica().(tools.API),
		started: make(chan struct{}, 100), finish: make(chan error), stop: make(chan struct{})}}
	opts.API, opts.Log = l.api, slog.New(slog.NewJSONHandler(l.log, nil))
	l.site = newSite(t, le, opts)
	le.Fake.AddAgent("ws-1", "agent-1", "Ingeniero")
	for i := range users {
		email := fmt.Sprintf("user%d@example.com", i)
		le.Fake.AddUser(email, ws1)
		cs := l.site.connect(t, fmt.Sprintf("user-%d", i), func(c map[string]any) { c["email"] = email }, elicit)
		linkEmail(t, cs, le.Fake, email)
		l.users = append(l.users, &env{cs: cs, fake: le.Fake})
	}
	le.Fake.AddIssue("ws-1", multicatest.Issue{Title: "Informe"})
	t.Cleanup(func() { close(l.api.stop) })
	return l
}

// limited are the tools with the limit: the short reads and the writes.
var limited = []*mcp.CallToolParams{
	{Name: "listar_workspaces"}, {Name: "listar_issues"}, {Name: "ver_issue", Arguments: map[string]any{"issue": "MW-1"}},
	{Name: "ver_estado"}, {Name: "buscar_issues", Arguments: map[string]any{"texto": "informe"}}, {Name: "contar_issues"},
	{Name: "listar_agentes"}, {Name: "listar_miembros"}, {Name: "listar_proyectos"}, {Name: "listar_squads"},
	{Name: "listar_autopilots"}, {Name: "listar_runtimes"},
	{Name: "crear_issue", Arguments: map[string]any{"titulo": "Nuevo", "sin_proyecto": true}},
	{Name: "comentar_issue", Arguments: map[string]any{"issue": "MW-1", "texto": "Hola"}},
	{Name: "asignar_agente", Arguments: map[string]any{"issue": "MW-1", "agente": "Ingeniero"}},
}

type callAnswer struct {
	text  string
	isErr bool
}

// hold starts a call and waits until it reads from Multica.
func (l *limitEnv) hold(t *testing.T, e *env, p *mcp.CallToolParams) (cancel context.CancelFunc, done chan callAnswer) {
	t.Helper()
	l.api.hold.Store(true)
	cancel, done = l.start(t, e, p)
	select {
	case <-l.api.started:
	case a := <-done:
		t.Fatalf("%s ended before its read: %q", p.Name, a.text)
	case <-time.After(5 * time.Second):
		t.Fatalf("%s did not start", p.Name)
	}
	l.api.hold.Store(false)
	return cancel, done
}

// start starts a call.
func (l *limitEnv) start(t *testing.T, e *env, p *mcp.CallToolParams) (context.CancelFunc, chan callAnswer) {
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	done := make(chan callAnswer, 1)
	go func() {
		res, err := e.cs.CallTool(ctx, p)
		if err != nil {
			done <- callAnswer{err.Error(), true}
			return
		}
		done <- callAnswer{res.Content[0].(*mcp.TextContent).Text, res.IsError}
	}()
	return cancel, done
}

func wait(t *testing.T, done chan callAnswer) callAnswer {
	t.Helper()
	select {
	case a := <-done:
		return a
	case <-time.After(8 * time.Second):
		t.Fatal("the call did not end")
		return callAnswer{}
	}
}

// full checks that the tools give the error want and do not read from Multica.
func (l *limitEnv) full(t *testing.T, e *env, want string, tools ...*mcp.CallToolParams) {
	t.Helper()
	before := l.api.reads.Load()
	for _, p := range tools {
		_, done := l.start(t, e, p)
		if a := wait(t, done); !a.isErr || a.text != want {
			t.Errorf("%s: error %v, %q", p.Name, a.isErr, a.text)
		}
	}
	if n := l.api.reads.Load() - before; n != 0 {
		t.Errorf("%d reads of Multica over the limit", n)
	}
}

// A user has 4 calls at a time. The other users go on, and also the long reads
// of that user, that have their own limit.
func TestCallsPerUser(t *testing.T) {
	l := newLimitEnv(t, 2, tools.Options{CallWait: 20 * time.Millisecond}, nil)
	for _, p := range []int{0, 2, 6, 12} { // also a write
		l.hold(t, l.users[0], limited[p])
	}
	l.full(t, l.users[0], fullUser, limited...)
	if log := l.log.String(); !strings.Contains(log, `"reason":"call_limit"`) || strings.Contains(log, "informe") {
		t.Errorf("log %s", log)
	}
	for _, p := range limited {
		if !strings.Contains(l.log.String(), `"tool":"`+p.Name+`"`) {
			t.Errorf("%s: the log does not say it", p.Name)
		}
	}
	if text, isErr, _ := l.users[1].tool(t, "listar_agentes", nil); isErr {
		t.Errorf("other user: %q", text)
	}
	for _, p := range longReads {
		if p == slowSearch {
			p = &mcp.CallToolParams{Name: "buscar_issues", Arguments: map[string]any{"texto": "informe", "desde": dec7}}
		}
		_, done := l.start(t, l.users[0], p)
		if a := wait(t, done); a.isErr {
			t.Errorf("long read %s: %q", p.Name, a.text)
		}
	}
}

// All the users together have 8 calls at a time.
func TestCallsInTotal(t *testing.T) {
	l := newLimitEnv(t, 3, tools.Options{CallWait: 20 * time.Millisecond}, nil)
	for _, e := range l.users[:2] {
		for range 4 {
			l.hold(t, e, limited[1])
		}
	}
	l.full(t, l.users[2], fullPod, limited...)
	l.full(t, l.users[0], fullUser, limited[1]) // the two limits
}

// A long read takes no place of the other calls.
func TestLongReadsTakeNoPlace(t *testing.T) {
	l := newLimitEnv(t, 1, tools.Options{CallWait: 20 * time.Millisecond}, nil)
	for range 2 {
		l.hold(t, l.users[0], runHistory)
	}
	for range 4 {
		l.hold(t, l.users[0], limited[1])
	}
}

// With no place, a call waits. It goes on when another call ends, however it
// ends. By default it waits 10 seconds.
func TestCallWaitsForAPlace(t *testing.T) {
	for name, end := range map[string]func(l *limitEnv, cancel context.CancelFunc){
		"al terminar": func(l *limitEnv, _ context.CancelFunc) { l.api.finish <- nil },
		"con error": func(l *limitEnv, _ context.CancelFunc) {
			l.api.finish <- &multica.APIError{Method: "GET", Path: "/x", Status: 500}
		},
		"con cancelación": func(_ *limitEnv, cancel context.CancelFunc) { cancel() },
	} {
		t.Run(name, func(t *testing.T) {
			l := newLimitEnv(t, 1, tools.Options{}, nil)
			var cancel context.CancelFunc
			for range 4 {
				cancel, _ = l.hold(t, l.users[0], limited[1])
			}
			_, done := l.start(t, l.users[0], limited[6])
			select {
			case a := <-done:
				t.Fatalf("did not wait: %q", a.text)
			case <-time.After(200 * time.Millisecond):
			}
			end(l, cancel)
			if a := wait(t, done); a.isErr {
				t.Errorf("after the wait: %q", a.text)
			}
		})
	}
}

// A read keeps its place for a limited time, also if the client goes away
// without a cancellation. A write has no limit: it can be half done.
func TestCallTimeLimit(t *testing.T) {
	l := newLimitEnv(t, 1, tools.Options{CallWait: 5 * time.Second, CallBudget: 300 * time.Millisecond}, nil)
	_, write := l.hold(t, l.users[0], limited[12])
	c := newCutter()
	gone := &env{cs: l.site.connectVia(t, c, "user-0", func(c map[string]any) { c["email"] = "user0@example.com" }, nil)}
	_, read := l.hold(t, l.users[0], limited[0])
	l.hold(t, gone, limited[1])
	l.hold(t, gone, limited[2])
	c.cut()
	_, done := l.start(t, l.users[0], limited[6])
	if a := wait(t, done); a.isErr {
		t.Errorf("no place after the limit: %q", a.text)
	}
	if a := wait(t, read); !a.isErr || a.text != "Multica no responde. Probá en un rato." {
		t.Errorf("read over the limit: error %v, %q", a.isErr, a.text)
	}
	select {
	case a := <-write:
		t.Fatalf("the write was cut: %q", a.text)
	default:
	}
	l.api.finish <- nil
	if a := wait(t, write); a.isErr {
		t.Errorf("write: %q", a.text)
	}
}

var assignEngineer = limited[14]

// A write that waits for the user has no place: 4 questions without an answer
// do not stop the reads. After the answer it takes a place again. With no
// place, it does nothing and says so.
func TestConfirmationHasNoPlace(t *testing.T) {
	asked, answers := make(chan struct{}, 10), make(chan struct{})
	l := newLimitEnv(t, 1, tools.Options{CallWait: time.Second},
		func(ctx context.Context, _ *mcp.ElicitRequest) (*mcp.ElicitResult, error) {
			asked <- struct{}{}
			select {
			case <-answers:
			case <-ctx.Done():
			}
			return &mcp.ElicitResult{Action: "accept", Content: map[string]any{"confirmar": true}}, nil
		})
	e := l.users[0]
	writes := make(chan callAnswer, 5)
	for range 5 {
		_, done := l.start(t, e, assignEngineer)
		select {
		case <-asked:
		case a := <-done:
			t.Fatalf("no question: %q", a.text)
		}
		go func() { writes <- <-done }()
	}
	if text, isErr, _ := e.tool(t, "listar_agentes", nil); isErr {
		t.Fatalf("read during the questions: %q", text)
	}
	for range 4 {
		l.hold(t, e, limited[1])
	}
	// next answers one question and returns the answer of its write.
	next := func() callAnswer {
		t.Helper()
		answers <- struct{}{}
		select {
		case a := <-writes:
			return a
		case <-time.After(8 * time.Second):
			t.Fatal("the write did not end")
			return callAnswer{}
		}
	}
	if a, want := next(), fullUser+" No hice ningún cambio."; !a.isErr || a.text != want {
		t.Errorf("confirmed with no place: error %v, %q", a.isErr, a.text)
	}
	if is := e.fake.Issues("ws-1")[0]; is.AssigneeID != "" {
		t.Errorf("the write ran: assignee %q", is.AssigneeID)
	}
	l.api.finish <- nil // one place
	for range 4 {
		if a := next(); a.isErr || !strings.HasPrefix(a.text, "Asigné el issue.") {
			t.Errorf("confirmed with a place: error %v, %q", a.isErr, a.text)
		}
	}
}

// A confirmed write that finds the queue of the user full does nothing and says
// so at once.
func TestConfirmationWithAFullQueue(t *testing.T) {
	asked, answer := make(chan struct{}, 1), make(chan struct{})
	l := newLimitEnv(t, 1, tools.Options{CallWait: time.Minute},
		func(ctx context.Context, _ *mcp.ElicitRequest) (*mcp.ElicitResult, error) {
			asked <- struct{}{}
			select {
			case <-answer:
			case <-ctx.Done():
			}
			return &mcp.ElicitResult{Action: "accept", Content: map[string]any{"confirmar": true}}, nil
		})
	confirm := sync.OnceFunc(func() { close(answer) })
	t.Cleanup(confirm) // a question without an answer stops the end of the test
	e := l.users[0]
	_, write := l.start(t, e, assignEngineer)
	select {
	case <-asked:
	case a := <-write:
		t.Fatalf("no question: %q", a.text)
	}
	for range 4 {
		l.hold(t, e, limited[1])
	}
	// 17 calls: when one of them is refused, the other 16 are in the queue.
	reads := make(chan callAnswer, 17)
	for range 17 {
		_, done := l.start(t, e, limited[6])
		go func() { reads <- <-done }()
	}
	if a := wait(t, reads); !a.isErr || a.text != fullUser {
		t.Fatalf("read with a full queue: error %v, %q", a.isErr, a.text)
	}
	confirm()
	if a, want := wait(t, write), fullUser+" No hice ningún cambio."; !a.isErr || a.text != want {
		t.Errorf("confirmed with a full queue: error %v, %q", a.isErr, a.text)
	}
	if is := e.fake.Issues("ws-1")[0]; is.AssigneeID != "" {
		t.Errorf("the write ran: assignee %q", is.AssigneeID)
	}
	if len(reads) != 0 {
		t.Errorf("a call of the queue ended: %+v", <-reads)
	}
}

// bigAPI gives lists and an issue of many MB.
type bigAPI struct{ tools.API }

var megabytes = strings.Repeat("x", 1<<20)

func (a *bigAPI) Agents(ctx context.Context, bearer, ws string) ([]multica.Agent, error) {
	list, err := a.API.Agents(ctx, bearer, ws)
	for i := range 8 {
		list = append(list, multica.Agent{ID: fmt.Sprint("big-", i), Name: fmt.Sprint("Grande ", i), Description: strings.Clone(megabytes)})
	}
	return list, err
}

func (a *bigAPI) GetIssue(ctx context.Context, bearer, ws, ref string) (multica.Issue, error) {
	is, err := a.API.GetIssue(ctx, bearer, ws, ref)
	is.Description = strings.Repeat("y", 8<<20)
	return is, err
}

// A question can wait 2 minutes: the lists of the workspace and the text of
// the issue do not stay in memory.
func TestConfirmationKeepsNoLists(t *testing.T) {
	heap := func() int64 {
		runtime.GC()
		var m runtime.MemStats
		runtime.ReadMemStats(&m)
		return int64(m.HeapAlloc)
	}
	var during int64
	le := linkingtest.New(t, discard())
	s := newSite(t, le, tools.Options{API: &bigAPI{le.Service.Multica().(tools.API)}})
	le.Fake.AddUser("user0@example.com", ws1)
	le.Fake.AddAgent("ws-1", "agent-1", "Ingeniero")
	le.Fake.AddIssue("ws-1", multicatest.Issue{Title: "Informe"})
	cs := s.connect(t, "user-0", func(c map[string]any) { c["email"] = "user0@example.com" },
		func(context.Context, *mcp.ElicitRequest) (*mcp.ElicitResult, error) {
			during = heap()
			return &mcp.ElicitResult{Action: "accept", Content: map[string]any{"confirmar": true}}, nil
		})
	linkEmail(t, cs, le.Fake, "user0@example.com")
	e := &env{cs: cs, fake: le.Fake}
	for _, p := range []*mcp.CallToolParams{assignEngineer,
		{Name: "comentar_issue", Arguments: map[string]any{"issue": "MW-1", "texto": "¿Cómo va?"}}} {
		during = 0
		before := heap()
		text, isErr, _ := e.tool(t, p.Name, p.Arguments.(map[string]any))
		if isErr || during == 0 || !strings.Contains(text, "Arrancó: Ingeniero") {
			t.Fatalf("%s: asked %v, %q", p.Name, during != 0, text)
		}
		if grown := during - before; grown > 4<<20 {
			t.Errorf("%s keeps %d bytes during the question", p.Name, grown)
		}
	}
}
