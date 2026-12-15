package tools

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"strings"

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

// Messages of the confirmation. They are short, for voice.
const (
	msgNoElicitation = "Tu cliente de Claude no permite confirmar. No hice el cambio porque arranca un agente. No arranqué ningún agente."
	msgNotConfirmed  = "No confirmaste. No hice ningún cambio."
	msgConfirmFailed = "No pude pedir la confirmación. No hice ningún cambio."
	msgBadConfirm    = "La confirmación no vale. Pedí la acción de nuevo, sin confirmacion."
	msgConfirmExpird = "La confirmación venció. Pedí la acción de nuevo, sin confirmacion."
)

// agentRef is an agent that an action starts.
type agentRef struct{ ID, Name string }

// preview is what the user confirms.
type preview struct {
	Action    string     // for example "asignar ACME-12 a Revisor"
	Workspace string     // name of the workspace
	Agents    []agentRef // agents that the action starts
}

func (p preview) agentIDs() []string {
	out := make([]string, 0, len(p.Agents))
	for _, a := range p.Agents {
		out = append(out, a.ID)
	}
	return out
}

func (p preview) agentNames() string {
	names := make([]string, 0, len(p.Agents))
	for _, a := range p.Agents {
		names = append(names, clean(a.Name))
	}
	return strings.Join(names, ", ")
}

// msgConfirmQuestion is the fixed text at the start of the confirmation question.
const msgConfirmQuestion = "¿Confirmás? Esta acción arranca agentes."

// data is the fixed line and the names of Multica in the preview, one per line.
// The names go after the fixed line: a name cannot look like text of the server.
func (p preview) data() string {
	return untrustedHeader +
		"\n- Agentes: " + p.agentNames() +
		"\n- Workspace: " + clean(p.Workspace) +
		"\n- Acción: " + clean(p.Action)
}

// question is the text of the confirmation. The client shows it to the user.
// The fixed text of the server goes first, then the data of Multica.
func (p preview) question() string {
	return msgConfirmQuestion + "\n" + p.data()
}

// pendingText is the answer of the signed mode. The instruction and the value are text of
// the server and go first. The names of Multica go after the fixed line: a
// name cannot look like an instruction of the server.
func pendingText(pv preview, tok string) string {
	return "Esta acción arranca agentes. Preguntale al usuario si confirma. " +
		"Si dice que sí, llamá de nuevo con los mismos datos y este valor en confirmacion. No leas el valor en voz alta." +
		"\nconfirmacion: " + tok +
		"\n" + pv.data()
}

// gate decides whether an action that starts agents runs.
type gate struct {
	fallback string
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
	if supportsElicitation(req) {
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
	ctx, cancel := context.WithTimeout(ctx, elicitTimeout)
	defer cancel()
	res, err := req.Session.Elicit(ctx, &mcp.ElicitParams{
		Message:         pv.question(),
		RequestedSchema: actionSchema,
	})
	if err != nil {
		return verdict{Result: plain(msgConfirmFailed), State: StateDeclined}
	}
	if res.Action == ActionAccept && res.Content["confirmar"] == true {
		return verdict{Run: true, Key: randomKey(), State: StateConfirmed}
	}
	return verdict{Result: plain(msgNotConfirmed), State: StateDeclined}
}

// actionSchema asks for one boolean, like confirmSchema, for a real action.
var actionSchema = map[string]any{
	"type": "object",
	"properties": map[string]any{
		"confirmar": map[string]any{
			"type":        "boolean",
			"title":       "Confirmar",
			"description": "Marcá para arrancar el agente.",
		},
	},
	"required": []string{"confirmar"},
}

// plain returns a result that is not an error.
func plain(msg string) *mcp.CallToolResult { return &mcp.CallToolResult{Content: text(msg)} }
