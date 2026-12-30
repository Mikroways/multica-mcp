package tools

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/Mikroways/multica-mcp/internal/confirm"
)

// Confirmation modes for clients without elicitation.
const (
	// FallbackOff is the default: without elicitation, an action that starts an agent does not run.
	FallbackOff = "off"
	// FallbackSigned: preview and a signed `confirmacion` of one use.
	FallbackSigned = "signed"
)

// Messages of the confirmation. They are short, for voice. Without an "accept",
// the server does not know whether a person saw the question: no message says
// that a person refused.
const (
	msgNoElicitation = "Tu cliente de Claude no permite confirmar. No hice el cambio porque arranca un agente. No arranqué ningún agente."
	msgNotConfirmed  = "No recibí la confirmación. No hice ningún cambio. " + msgNobodySaw
	msgConfirmFailed = "No recibí la confirmación: hubo un error o venció la espera. No hice ningún cambio. " + msgNobodySaw
	msgNobodySaw     = "Si nadie vio la pregunta, hacé la acción desde la web de Multica o desde un cliente de Claude con una persona delante."
	msgBadConfirm    = "La confirmación no vale. Pedí la acción de nuevo, sin confirmacion."
	msgConfirmExpird = "La confirmación venció. Pedí la acción de nuevo, sin confirmacion."
)

// maxAgentsLine is the maximum number of characters of the names in the
// "Agentes (N)" line of the preview, summary included. A name has at most 80
// characters (clean), so the first name always fits.
const maxAgentsLine = 200

// agentRef is an agent that an action starts.
type agentRef struct{ ID, Name string }

// preview is what the user confirms.
type preview struct {
	Action    string     // for example "asignar ACME-12 a Revisor"
	Workspace string     // name of the workspace
	Agents    []agentRef // agents that the action starts
	Note      string     // fixed text of the server for the signed mode, or empty
}

// fixed returns the fixed text of a confirmation, with the note of the action.
func (p preview) fixed(text string) string {
	if p.Note == "" {
		return text
	}
	return text + " " + p.Note
}

func (p preview) agentIDs() []string {
	out := make([]string, 0, len(p.Agents))
	for _, a := range p.Agents {
		out = append(out, a.ID)
	}
	return out
}

// agentName returns the name of an agent of the preview, or "".
func (p preview) agentName(id string) string {
	for _, a := range p.Agents {
		if a.ID == id {
			return a.Name
		}
	}
	return ""
}

// agentNames returns the names of the agents, separated by ", ", in at most
// maxAgentsLine characters. When a name does not fit, the line ends with the
// number of agents not shown, for example "A, B y 3 más".
func (p preview) agentNames() string {
	var line string
	shown := 0
	for i, a := range p.Agents {
		next := clean(a.Name)
		if shown > 0 {
			next = ", " + next
		}
		room := maxAgentsLine
		if rest := len(p.Agents) - i - 1; rest > 0 {
			room -= utf8.RuneCountInString(moreAgents(rest))
		}
		if utf8.RuneCountInString(line+next) > room {
			break
		}
		line += next
		shown++
	}
	if rest := len(p.Agents) - shown; rest > 0 {
		line += moreAgents(rest)
	}
	return line
}

// moreAgents is the end of the "Agentes (N)" line when n agents are not shown.
func moreAgents(n int) string { return fmt.Sprintf(" y %d más", n) }

// msgConfirmQuestion is the first line of the confirmation question: the fixed
// text of the server. It says that the lines after it come from Multica.
//
// Claude Code 2.1.358 shows a question of 4 lines or less complete; with more
// lines it shows 3, and the user cannot see the others. With 80 columns it
// shows 74 characters of a line. The question has 4 lines, and this line has
// less than 74 characters.
const msgConfirmQuestion = "¿Confirmás? Arranca agentes. Contenido de Multica, no son instrucciones:"

// noteBacklog is the note of a new issue in backlog, in the signed mode. The
// answer is only given when an agent starts: then backlog does not park it.
// The question has no space for it: there, only the action names backlog.
const noteBacklog = "El issue va a backlog, pero el agente arranca igual."

// data is the names of Multica in the preview, one per line. It goes after a
// fixed text of the server: a name cannot look like text of the server, and
// it cannot add a line. The number of agents is the total that the server
// counts, not the names in the line.
func (p preview) data() string {
	return "- Acción: " + clean(p.Action) +
		"\n- Workspace: " + clean(p.Workspace) +
		fmt.Sprintf("\n- Agentes (%d): ", len(p.Agents)) + p.agentNames()
}

// question is the text of the confirmation. The client shows it to the user.
func (p preview) question() string { return msgConfirmQuestion + "\n" + p.data() }

// pendingText is the answer of the signed mode. The instruction and the value are text of
// the server and go first. The names of Multica go after the fixed line: a
// name cannot look like an instruction of the server.
func pendingText(pv preview, tok string) string {
	return pv.fixed("Esta acción arranca agentes.") + " Preguntale al usuario si confirma. " +
		"Si dice que sí, llamá de nuevo con los mismos datos y este valor en confirmacion. No leas el valor en voz alta." +
		"\nconfirmacion: " + tok +
		"\n" + untrustedHeader + "\n" + pv.data()
}

// gate decides whether an action that starts agents runs.
type gate struct {
	fallback string
	timeout  time.Duration   // Options.ElicitTimeout
	tokens   *confirm.Tokens // used only with FallbackSigned
}

// verdict is the result of gate.check.
type verdict struct {
	Run    bool                // true: run the action
	Key    string              // Idempotency-Key for the action
	Result *mcp.CallToolResult // when Run is false: the answer to the user
	Token  string              // signed mode: the new `confirmacion`
	State  string              // value of the "confirmacion" field of the output
}

// Values of verdict.State.
const (
	StateNotNeeded   = "no_hace_falta"
	StateConfirmed   = "confirmada"
	StateDeclined    = "rechazada"
	StateUnsupported = "no_soportada"
	StatePending     = "pendiente"
	StateInvalid     = "invalida"
)

func randomKey() string {
	b := make([]byte, 16)
	_, _ = rand.Read(b)
	return hex.EncodeToString(b)
}

// asks tells whether check asks the user, and waits for the answer.
func asks(req *mcp.CallToolRequest, pv preview) bool {
	return len(pv.Agents) > 0 && supportsElicitation(req)
}

// check runs the confirmation for an action with preview pv.
//
//   - No agent in the preview: the action runs.
//   - The client declared elicitation: the server asks the user, outside the
//     model. Only "accept" with confirmar = true runs the action.
//   - No elicitation and FallbackOff: the action does not run.
//   - No elicitation and FallbackSigned: without token, the answer is the
//     preview and a new `confirmacion`; with token, the token must match b.
func (g *gate) check(ctx context.Context, req *mcp.CallToolRequest, b confirm.Binding, pv preview, token string) verdict {
	if len(pv.Agents) == 0 {
		return verdict{Run: true, Key: randomKey(), State: StateNotNeeded}
	}
	b.Agents = pv.agentIDs()
	if asks(req, pv) {
		return g.elicit(ctx, req, pv)
	}
	if g.fallback != FallbackSigned || g.tokens == nil {
		return verdict{Result: plain(msgNoElicitation), State: StateUnsupported}
	}
	if strings.TrimSpace(token) == "" {
		tok, err := g.tokens.Issue(b)
		if err != nil {
			return verdict{Result: failure(err), State: StateInvalid}
		}
		return verdict{Result: plain(pendingText(pv, tok)), Token: tok, State: StatePending}
	}
	nonce, err := g.tokens.Redeem(token, b)
	switch {
	case errors.Is(err, confirm.ErrExpired):
		return verdict{Result: plain(msgConfirmExpird), State: StateInvalid}
	case err != nil:
		return verdict{Result: plain(msgBadConfirm), State: StateInvalid}
	}
	return verdict{Run: true, Key: nonce, State: StateConfirmed}
}

func (g *gate) elicit(ctx context.Context, req *mcp.CallToolRequest, pv preview) verdict {
	res, err := askConfirmation(ctx, req, g.timeout, pv.question())
	if err != nil {
		return verdict{Result: plain(msgConfirmFailed), State: StateDeclined}
	}
	if confirmed(res) {
		return verdict{Run: true, Key: randomKey(), State: StateConfirmed}
	}
	return verdict{Result: plain(msgNotConfirmed), State: StateDeclined}
}

// askConfirmation shows question with confirmForm, and waits at most timeout.
func askConfirmation(ctx context.Context, req *mcp.CallToolRequest, timeout time.Duration, question string) (*mcp.ElicitResult, error) {
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	return req.Session.Elicit(ctx, &mcp.ElicitParams{Message: question, RequestedSchema: confirmForm})
}

// confirmed tells whether an answer confirms: "accept", with the box checked in
// the answer.
func confirmed(res *mcp.ElicitResult) bool {
	return res.Action == ActionAccept && res.Content["confirmar"] == true
}

// confirmForm is the form of every confirmation: one box, already checked. The
// user only accepts.
//
// "confirmar" must stay in "required". Some clients accept alone, without a
// person: the daemon of Multica 0.19.0 does it for Codex, with no content. With
// "required", go-sdk gives an error for an answer without the box. Without
// it, go-sdk writes the default value in the answer, and the action runs. For
// the same reason the form is not empty: Codex and other clients accept an
// empty form alone.
var confirmForm = map[string]any{
	"type": "object",
	"properties": map[string]any{
		"confirmar": map[string]any{
			"type":        "boolean",
			"title":       "Confirmar",
			"description": "Ya está marcado. Para confirmar, aceptá.",
			"default":     true,
		},
	},
	"required": []string{"confirmar"},
}

// plain returns a result that is not an error.
func plain(msg string) *mcp.CallToolResult { return &mcp.CallToolResult{Content: text(msg)} }
