// Package tools defines the MCP tools of the server.
//
// Tools of stage 1, without side effects:
//   - estado_cuenta: who the user is, and the state of the Multica account link.
//   - probar_confirmacion: asks for a confirmation with MCP elicitation and reports the answer.
//     It shows whether each Claude client supports elicitation.
//
// Tools of stage 2 (account.go, workspaces.go): vincular_cuenta,
// confirmar_codigo, desvincular_cuenta and listar_workspaces.
//
// Tools of stage 3 (read.go, write.go): listar_issues, ver_issue, ver_estado,
// crear_issue, comentar_issue and asignar_agente. The writes that start an
// agent need a confirmation (gate.go).
//
// Reports (count.go, dates.go): contar_issues, and the date filter and the
// cursor of listar_issues. They read the issue table of Multica.
//
// Agents (agents.go, runs.go): listar_agentes and historial_ejecuciones.
// They read allow-lists of fields: never the instructions, the MCP
// configuration, the environment or the credentials of an agent or a run.
//
// Directory (directory.go): listar_miembros and listar_proyectos. A person has
// a name and an ID, never an email (multica.PersonName).
//
// Use (usage.go): uso_personas, who used Multica and how much. Only names, IDs
// and numbers.
//
// Tokens and hours (runtime_usage.go): uso_runtime and actividad_runtime, the
// token use of a workspace and the hours with the most runs. Only the names of
// the models and numbers.
//
// Overview (overview.go, summary.go): listar_squads, listar_autopilots,
// listar_runtimes and resumen_workspace. Never the instructions of a squad, the
// prompt or the webhook of an autopilot, or the machine of a runtime. The
// summary has only numbers and the names of the statuses.
package tools

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/Mikroways/multica-mcp/internal/confirm"
	"github.com/Mikroways/multica-mcp/internal/keyring"
	"github.com/Mikroways/multica-mcp/internal/linking"
	"github.com/Mikroways/multica-mcp/internal/oauth"
)

// defaultElicitTimeout is the default of Options.ElicitTimeout.
const defaultElicitTimeout = 2 * time.Minute

// Elicitation actions. "unsupported" and "error" are local values; the others come from MCP.
const (
	ActionAccept      = "accept"
	ActionDecline     = "decline"
	ActionCancel      = "cancel"
	ActionUnsupported = "unsupported"
	ActionError       = "error"
)

// NoInput is the input of a tool without parameters.
type NoInput struct{}

// Values of AccountStatus.State.
const (
	StateLinked   = "vinculada"
	StateUnlinked = "sin_vincular"
	StateExpired  = "vencida"
)

// AccountStatus is the structured output of estado_cuenta.
type AccountStatus struct {
	Name        string `json:"nombre"`
	Linked      bool   `json:"vinculada"`
	State       string `json:"estado"`
	Elicitation bool   `json:"soporta_elicitacion" jsonschema:"El cliente declaró que puede preguntar. No dice que haya una persona para contestar."`
}

// ConfirmationTest is the structured output of probar_confirmacion.
type ConfirmationTest struct {
	Elicitation bool   `json:"soporta_elicitacion" jsonschema:"El cliente declaró que puede preguntar. No dice que haya una persona para contestar."`
	Action      string `json:"accion"`
	Confirmed   bool   `json:"confirmo"`
}

// Options configures the tools.
type Options struct {
	// Fallback is the confirmation mode for clients without elicitation:
	// FallbackOff (default) or FallbackSigned.
	Fallback string
	// ConfirmationMAC signs the `confirmacion` values. Required with FallbackSigned.
	ConfirmationMAC *keyring.MAC
	// API is the Multica client of the issue tools. Default: links.Multica().
	API API
	// Log receives the errors of the tools. Default: no log.
	Log *slog.Logger
	// SearchBudget is the time for the reads of one buscar_issues with a
	// date. Default: 30 s.
	SearchBudget time.Duration
	// LongReadBudget is the time that one long read can keep its place.
	// Default: 60 s.
	LongReadBudget time.Duration
	// CallWait is the time that a call waits for a place (call_places.go).
	// Default: 10 s.
	CallWait time.Duration
	// CallBudget is the time that a short read can keep its place.
	// Default: 60 s.
	CallBudget time.Duration
	// CronBudget is the time to read the schedules of one page of
	// listar_autopilots. Default: 20 s.
	CronBudget time.Duration
	// ElicitTimeout is the maximum time to wait for the answer to a
	// confirmation question. Default: 2 min.
	ElicitTimeout time.Duration
	// Now is the clock of the windows in days (uso_runtime, actividad_runtime
	// and resumen_workspace). Default: time.Now.
	Now func() time.Time
}

// confirmationTTL is the life of a `confirmacion` value.
const confirmationTTL = 5 * time.Minute

// NewServer returns an MCP server with all the tools.
func NewServer(version string, links *linking.Service, opts Options) (*mcp.Server, error) {
	s := mcp.NewServer(&mcp.Implementation{Name: "multica-mcp", Title: "Multica", Version: version}, nil)
	if err := Register(s, links, opts); err != nil {
		return nil, err
	}
	return s, nil
}

// Register adds all the tools to s.
func Register(s *mcp.Server, links *linking.Service, opts Options) error {
	h := &handlers{links: links, api: opts.API, log: opts.Log, searchBudget: opts.SearchBudget, longReadBudget: opts.LongReadBudget,
		cronBudget: opts.CronBudget, callWait: opts.CallWait, callBudget: opts.CallBudget, now: opts.Now}
	if h.now == nil {
		h.now = time.Now
	}
	if h.searchBudget <= 0 {
		h.searchBudget = defaultSearchBudget
	}
	if h.longReadBudget <= 0 {
		h.longReadBudget = defaultLongReadBudget
	}
	if h.callWait <= 0 {
		h.callWait = defaultCallWait
	}
	if h.callBudget <= 0 {
		h.callBudget = defaultCallBudget
	}
	if h.cronBudget <= 0 {
		h.cronBudget = defaultCronBudget
	}
	if h.gate.timeout = opts.ElicitTimeout; h.gate.timeout <= 0 {
		h.gate.timeout = defaultElicitTimeout
	}
	if h.api == nil {
		api, ok := links.Multica().(API)
		if !ok {
			return errors.New("tools: the Multica client of the linking service has no issue API")
		}
		h.api = api
	}
	if h.log == nil {
		h.log = slog.New(slog.DiscardHandler)
	}
	switch opts.Fallback {
	case "", FallbackOff:
		h.gate.fallback = FallbackOff
	case FallbackSigned:
		if opts.ConfirmationMAC == nil {
			return errors.New("tools: the signed confirmation needs the confirmation key")
		}
		h.gate.fallback = FallbackSigned
		h.gate.tokens = confirm.NewTokens(opts.ConfirmationMAC, confirmationTTL, time.Now)
	default:
		return fmt.Errorf("tools: unknown confirmation fallback %q (use %s or %s)", opts.Fallback, FallbackOff, FallbackSigned)
	}

	mcp.AddTool(s, &mcp.Tool{
		Name:  "estado_cuenta",
		Title: "Estado de la cuenta",
		Description: "Dice quién sos y si tu cuenta de Multica está vinculada. " +
			"También dice si este cliente de Claude soporta confirmaciones. No cambia nada.",
		Annotations: &mcp.ToolAnnotations{ReadOnlyHint: true, OpenWorldHint: new(false)},
	}, h.accountStatus)

	mcp.AddTool(s, &mcp.Tool{
		Name:  "probar_confirmacion",
		Title: "Probar confirmación",
		Description: "Prueba: pide una confirmación y dice qué contestó el cliente. " +
			"No hace ningún cambio. Sirve para saber si este cliente de Claude muestra confirmaciones.",
		Annotations: &mcp.ToolAnnotations{ReadOnlyHint: true, IdempotentHint: true, OpenWorldHint: new(false)},
	}, h.confirmationTest)

	registerAccount(s, h)
	registerWorkspaces(s, h)
	registerRead(s, h)
	registerSearch(s, h)
	registerCount(s, h)
	registerAgents(s, h)
	registerDirectory(s, h)
	registerUsage(s, h)
	registerRuntimeUsage(s, h)
	registerOverview(s, h)
	registerSummary(s, h)
	registerWrite(s, h)
	return nil
}

// handlers holds the dependencies of the tools.
type handlers struct {
	links *linking.Service
	api   API
	log   *slog.Logger
	gate  gate
	last  lastWorkspace
	// long limits the long reads at a time.
	long longReads
	// places limits the short reads and the writes at a time.
	places callPlaces
	// callWait is Options.CallWait.
	callWait time.Duration
	// callBudget is Options.CallBudget.
	callBudget time.Duration
	// searchBudget is Options.SearchBudget.
	searchBudget time.Duration
	// longReadBudget is Options.LongReadBudget.
	longReadBudget time.Duration
	// cronBudget is Options.CronBudget.
	cronBudget time.Duration
	now        func() time.Time
}

func text(s string) []mcp.Content { return []mcp.Content{&mcp.TextContent{Text: s}} }

// supportsElicitation reports whether the client declared the elicitation capability.
func supportsElicitation(req *mcp.CallToolRequest) bool {
	if req.Session == nil {
		return false
	}
	p := req.Session.InitializeParams()
	return p != nil && p.Capabilities != nil && p.Capabilities.Elicitation != nil
}

func identity(req *mcp.CallToolRequest) (oauth.Identity, error) {
	if req.Extra == nil {
		return oauth.Identity{}, errors.New("No pude leer tu identidad.")
	}
	id, ok := oauth.IdentityFromTokenInfo(req.Extra.TokenInfo)
	if !ok {
		return oauth.Identity{}, errors.New("No pude leer tu identidad.")
	}
	return id, nil
}

// displayName returns the name to show to the user. The name comes from
// Keycloak: clean() makes it one line, like a text of Multica. clean() runs
// before the choice, so a claim with only control characters is not chosen.
func displayName(id oauth.Identity) string {
	for _, name := range []string{id.Name, id.PreferredUsername} {
		if n := clean(name); n != "" {
			return n
		}
	}
	return "usuario"
}

func (h *handlers) accountStatus(ctx context.Context, req *mcp.CallToolRequest, _ NoInput) (*mcp.CallToolResult, AccountStatus, error) {
	id, err := identity(req)
	if err != nil {
		return nil, AccountStatus{}, err
	}
	st, err := h.links.Status(ctx, id)
	if err != nil {
		return failure(err), AccountStatus{}, nil
	}
	out := AccountStatus{Name: displayName(id), Elicitation: supportsElicitation(req)}
	msg := "Sos " + out.Name + "."
	switch st {
	case linking.StateActive:
		out.Linked, out.State = true, StateLinked
		msg += " Tu cuenta de Multica está vinculada."
	case linking.StateInvalid:
		out.State = StateExpired
		msg += " Tu vinculación con Multica venció. Decí 'vincular cuenta'."
	default:
		out.State = StateUnlinked
		msg += " Tu cuenta de Multica está sin vincular."
	}
	if out.Elicitation {
		msg += " Tu cliente soporta confirmaciones."
	} else {
		msg += " Tu cliente no soporta confirmaciones."
	}
	return &mcp.CallToolResult{Content: text(msg)}, out, nil
}

// confirmationTest asks with the form and the wait of a real action.
func (h *handlers) confirmationTest(ctx context.Context, req *mcp.CallToolRequest, _ NoInput) (*mcp.CallToolResult, ConfirmationTest, error) {
	if _, err := identity(req); err != nil {
		return nil, ConfirmationTest{}, err
	}
	out := ConfirmationTest{Elicitation: supportsElicitation(req)}
	if !out.Elicitation {
		out.Action = ActionUnsupported
		return &mcp.CallToolResult{Content: text(
			"Tu cliente no soporta confirmaciones (elicitación MCP). No pude pedir la confirmación.")}, out, nil
	}

	res, err := askConfirmation(ctx, req, h.gate.timeout, "Prueba de confirmación de Multica. No hace ningún cambio. ¿Confirmás?")
	if err != nil {
		out.Action = ActionError
		return &mcp.CallToolResult{Content: text(
			"Tu cliente declara confirmaciones, pero no recibí la confirmación: hubo un error o venció la espera.")}, out, nil
	}

	out.Action = res.Action
	var msg string
	switch res.Action {
	case ActionAccept:
		out.Confirmed = confirmed(res)
		if out.Confirmed {
			msg = "Resultado: confirmaste."
		} else {
			msg = "Resultado: aceptaste el formulario, pero no confirmaste."
		}
	case ActionDecline, ActionCancel:
		msg = "Resultado: no recibí la confirmación (" + res.Action + ")."
	default:
		msg = "Resultado: respuesta desconocida."
	}
	return &mcp.CallToolResult{Content: text(msg + " La prueba no hizo ningún cambio.")}, out, nil
}
