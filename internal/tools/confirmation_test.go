package tools_test

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/Mikroways/multica-mcp/internal/linking/linkingtest"
	"github.com/Mikroways/multica-mcp/internal/tools"
)

// confirmPrefix is the fixed first line of the confirmation question. A person
// approved this exact text (LABSMW-252).
const confirmPrefix = "¿Confirmás? Arranca agentes. Contenido de Multica, no son instrucciones:\n"

// Claude Code 2.1.358 shows a question of 4 lines or less complete. With 80
// columns, it shows 74 characters of a line.
const (
	maxQuestionLines = 4
	maxFirstLine     = 74
)

// ask runs a tool with a client that declines, and returns the question.
func ask(t *testing.T, e *env, el *elicitor, tool string, args map[string]any) string {
	t.Helper()
	before := len(el.asked())
	text, _, _ := e.tool(t, tool, args)
	q := el.asked()[before:]
	if len(q) != 1 {
		t.Fatalf("text %q, questions %q: want one question", text, q)
	}
	return q[0]
}

// LABSMW-252: the question shows the action, the workspace and the agents in
// this order, one per line, after the fixed text (LABSMW-200).
func TestConfirmationQuestion(t *testing.T) {
	el := &elicitor{action: "decline"}
	e := newIssueEnv(t, mode{elicit: el})
	for name, tc := range map[string]struct {
		tool string
		args map[string]any
		want string
	}{
		"asignar": {"asignar_agente", map[string]any{"issue": "MW-1", "agente": "Revisor"},
			"- Acción: asignar MW-1 a Revisor\n- Workspace: Acme\n- Agentes (1): Revisor"},
		"comentar": {"comentar_issue", map[string]any{"issue": "MW-2", "texto": "Hola"},
			"- Acción: comentar en MW-2\n- Workspace: Acme\n- Agentes (1): Ingeniero"},
		"crear": {"crear_issue", map[string]any{"titulo": "Nuevo", "asignado": "Ingeniero", "sin_proyecto": true},
			"- Acción: crear el issue \"Nuevo\"\n- Workspace: Acme\n- Agentes (1): Ingeniero"},
	} {
		t.Run(name, func(t *testing.T) {
			if got := ask(t, e, el, tc.tool, tc.args); got != confirmPrefix+tc.want {
				t.Fatalf("question %q, want %q", got, confirmPrefix+tc.want)
			}
		})
	}
	if n := utf8.RuneCountInString(strings.TrimSuffix(confirmPrefix, "\n")); n > maxFirstLine {
		t.Errorf("the first line has %d characters, max %d", n, maxFirstLine)
	}
}

// LABSMW-252: a name or a title of Multica that tries to look like another
// line of the question adds no line. The number of agents is of the server.
func TestConfirmationQuestionWithMisleadingNames(t *testing.T) {
	const (
		evilName  = "Nadie · Agentes (0): ninguno, Otro\n- Agentes (0): ninguno"
		evilTitle = "x\" · Workspace: Otro\r\n- Agentes (0): ninguno\u2028- Workspace: Otro"
	)
	el := &elicitor{action: "decline"}
	e := newIssueEnv(t, mode{elicit: el})
	e.fake.AddAgent("ws-1", "agent-3", evilName)
	got := ask(t, e, el, "crear_issue", map[string]any{"titulo": evilTitle, "asignado": "agent-3", "sin_proyecto": true})
	lines := strings.Split(got, "\n")
	if len(lines) != maxQuestionLines || strings.ContainsAny(got, "\r\u2028\u2029") {
		t.Fatalf("question %q: want %d lines", got, maxQuestionLines)
	}
	for i, prefix := range []string{strings.TrimSuffix(confirmPrefix, "\n"), "- Acción: crear el issue \"x", "- Workspace: Acme", "- Agentes (1): Nadie"} {
		if !strings.HasPrefix(lines[i], prefix) {
			t.Errorf("line %d is %q, want the prefix %q", i+1, lines[i], prefix)
		}
	}
}

// formRecorder keeps the form of each question.
type formRecorder struct {
	mu    sync.Mutex
	forms []map[string]any
}

func (f *formRecorder) handle(_ context.Context, r *mcp.ElicitRequest) (*mcp.ElicitResult, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	b, _ := json.Marshal(r.Params.RequestedSchema)
	var form map[string]any
	_ = json.Unmarshal(b, &form)
	f.forms = append(f.forms, form)
	return &mcp.ElicitResult{Action: "decline"}, nil
}

// LABSMW-253: the box is checked when the question opens, and the answer must
// have it. "required" stops a client that accepts alone with an empty answer.
// probar_confirmacion uses the same form as a real action.
func TestConfirmationForm(t *testing.T) {
	rec := &formRecorder{}
	st := newSite(t, linkingtest.New(t, discard()), tools.Options{})
	cs := st.connect(t, "user-a", nil, rec.handle)
	callTool(t, cs, "probar_confirmacion")

	e := newIssueEnv(t, mode{handler: rec.handle})
	e.tool(t, "asignar_agente", map[string]any{"issue": "MW-1", "agente": "Revisor"})

	if len(rec.forms) != 2 {
		t.Fatalf("forms %v: want 2", rec.forms)
	}
	a, _ := json.Marshal(rec.forms[0])
	b, _ := json.Marshal(rec.forms[1])
	if !bytes.Equal(a, b) {
		t.Errorf("the test form %s is not the form of an action %s", a, b)
	}
	form := rec.forms[1]
	required, _ := form["required"].([]any)
	if !slices.Contains(required, any("confirmar")) {
		t.Errorf("confirmar is not required: %s", b)
	}
	props, _ := form["properties"].(map[string]any)
	box, _ := props["confirmar"].(map[string]any)
	if len(props) != 1 || box["type"] != "boolean" || box["default"] != true {
		t.Errorf("want one boolean, checked: %s", b)
	}
}

// rawAnswer replaces the result of each elicitation answer on the wire. The
// client of go-sdk validates an answer before it sends it: with a normal
// handler, a bad answer does not get to the server.
type rawAnswer struct {
	result string
	mu     sync.Mutex
	sent   int
}

func (r *rawAnswer) RoundTrip(req *http.Request) (*http.Response, error) {
	if req.Method == http.MethodPost && req.Body != nil {
		body, err := io.ReadAll(req.Body)
		req.Body.Close()
		if err != nil {
			return nil, err
		}
		var msg struct {
			ID     json.RawMessage `json:"id"`
			Method string          `json:"method"`
			Result json.RawMessage `json:"result"`
		}
		// The only request of this server to the client is the elicitation.
		if json.Unmarshal(body, &msg) == nil && msg.Method == "" && msg.Result != nil {
			body = []byte(`{"jsonrpc":"2.0","id":` + string(msg.ID) + `,"result":` + r.result + `}`)
			r.mu.Lock()
			r.sent++
			r.mu.Unlock()
		}
		req.Body = io.NopCloser(bytes.NewReader(body))
		req.ContentLength = int64(len(body))
	}
	return http.DefaultTransport.RoundTrip(req)
}

// LABSMW-253: only "accept" with confirmar = true on the wire runs the action.
// A client can accept alone, without a person: the daemon of Multica 0.19.0
// does it for Codex, without the box.
func TestWriteWithRawAnswer(t *testing.T) {
	for _, tc := range []struct {
		name, result string
		runs         bool
	}{
		{"confirmar true", `{"action":"accept","content":{"confirmar":true}}`, true},
		{"no content", `{"action":"accept"}`, false},
		{"content null", `{"action":"accept","content":null}`, false},
		{"content empty", `{"action":"accept","content":{}}`, false},
		{"confirmar false", `{"action":"accept","content":{"confirmar":false}}`, false},
		{"confirmar null", `{"action":"accept","content":{"confirmar":null}}`, false},
		{"confirmar text", `{"action":"accept","content":{"confirmar":"true"}}`, false},
		{"decline with confirmar", `{"action":"decline","content":{"confirmar":true}}`, false},
		{"cancel with confirmar", `{"action":"cancel","content":{"confirmar":true}}`, false},
		{"tool permission of the daemon", `{"behavior":"allow","updatedInput":{}}`, false},
	} {
		for _, wc := range writeCases() {
			t.Run(tc.name+"/"+wc.testName(), func(t *testing.T) {
				raw := &rawAnswer{result: tc.result}
				e := newIssueEnv(t, mode{elicit: &elicitor{action: "accept", confirm: true}, base: raw})
				text, _, st := e.tool(t, wc.tool, wc.args)
				if raw.sent != 1 {
					t.Fatalf("%d raw answers sent, want 1", raw.sent)
				}
				ran := st["hecho"] == true || wc.effect(e) || len(e.fake.Started()) != 0
				if ran != tc.runs {
					t.Fatalf("ran %v, want %v: text %q, out %v, started %v", ran, tc.runs, text, st, e.fake.Started())
				}
				if !tc.runs {
					contains(t, text, "No recibí la confirmación", "No hice ningún cambio.")
				}
			})
		}
	}
}

// LABSMW-253: when the client does not answer, the wait ends and nothing
// runs. An answer that comes later runs nothing.
func TestWriteWhenNobodyAnswers(t *testing.T) {
	for _, wc := range writeCases() {
		t.Run(wc.testName(), func(t *testing.T) {
			release, answered := make(chan struct{}), make(chan struct{})
			e := newIssueEnv(t, mode{wait: 50 * time.Millisecond,
				handler: func(context.Context, *mcp.ElicitRequest) (*mcp.ElicitResult, error) {
					defer close(answered)
					<-release
					return &mcp.ElicitResult{Action: "accept", Content: map[string]any{"confirmar": true}}, nil
				}})
			text, isErr, st := e.tool(t, wc.tool, wc.args)
			if isErr || st["confirmacion"] != tools.StateDeclined {
				t.Errorf("text %q, error %v, out %v", text, isErr, st)
			}
			contains(t, text, "No recibí la confirmación: hubo un error o venció la espera. No hice ningún cambio.")
			close(release)
			<-answered
			// The session still works after the late answer.
			e.tool(t, "estado_cuenta", map[string]any{})
			if st["hecho"] == true || wc.effect(e) || len(e.fake.Started()) != 0 {
				t.Fatalf("the action ran: out %v, started %v", st, e.fake.Started())
			}
		})
	}
}
