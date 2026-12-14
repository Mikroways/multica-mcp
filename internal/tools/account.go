package tools

import (
	"context"
	"errors"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/Mikroways/multica-mcp/internal/linking"
)

// CodeInput is the input of confirmar_codigo.
type CodeInput struct {
	Code string `json:"codigo" jsonschema:"Código de 6 números que llegó por email."`
}

// Result is the structured output of the account tools.
type Result struct {
	OK bool `json:"ok"`
}

func registerAccount(s *mcp.Server, h *handlers) {
	mcp.AddTool(s, &mcp.Tool{
		Name:  "vincular_cuenta",
		Title: "Vincular cuenta de Multica",
		Description: "Vincula tu cuenta de Multica. Manda un código a tu email. " +
			"Después usá confirmar_codigo con ese código. Se hace una sola vez.",
		Annotations: &mcp.ToolAnnotations{DestructiveHint: new(false), OpenWorldHint: new(true)},
	}, h.startLink)

	mcp.AddTool(s, &mcp.Tool{
		Name:        "confirmar_codigo",
		Title:       "Confirmar código",
		Description: "Confirma el código de 6 números que llegó por email y termina la vinculación de tu cuenta de Multica.",
		Annotations: &mcp.ToolAnnotations{DestructiveHint: new(false), OpenWorldHint: new(true)},
	}, h.confirmCode)

	mcp.AddTool(s, &mcp.Tool{
		Name:  "desvincular_cuenta",
		Title: "Desvincular cuenta de Multica",
		Description: "Desvincula tu cuenta de Multica y revoca el token del conector. " +
			"Pedí confirmación al usuario antes de usarla. Para volver a usar Multica hay que vincular otra vez.",
		Annotations: &mcp.ToolAnnotations{DestructiveHint: new(true), IdempotentHint: true, OpenWorldHint: new(true)},
	}, h.unlink)
}

func done(msg string) (*mcp.CallToolResult, Result, error) {
	return &mcp.CallToolResult{Content: text(msg)}, Result{OK: true}, nil
}

func (h *handlers) startLink(ctx context.Context, req *mcp.CallToolRequest, _ NoInput) (*mcp.CallToolResult, Result, error) {
	id, err := identity(req)
	if err != nil {
		return nil, Result{}, err
	}
	already, err := h.links.StartLink(ctx, id)
	if err != nil {
		return failure(err), Result{}, nil
	}
	if already {
		return done("Tu cuenta ya está vinculada.")
	}
	return done("Te mandé un código a tu email. Decime el código.")
}

func (h *handlers) confirmCode(ctx context.Context, req *mcp.CallToolRequest, in CodeInput) (*mcp.CallToolResult, Result, error) {
	id, err := identity(req)
	if err != nil {
		return nil, Result{}, err
	}
	if err := h.links.ConfirmCode(ctx, id, in.Code); err != nil {
		if errors.Is(err, linking.ErrKeyUnavailable) {
			// Do not tell which control failed, so the answer does not help to guess
			// the cause.
			return &mcp.CallToolResult{IsError: true, Content: text(msgLinkFailed)}, Result{}, nil
		}
		return failure(err), Result{}, nil
	}
	return done("Cuenta vinculada.")
}

func (h *handlers) unlink(ctx context.Context, req *mcp.CallToolRequest, _ NoInput) (*mcp.CallToolResult, Result, error) {
	id, err := identity(req)
	if err != nil {
		return nil, Result{}, err
	}
	err = h.links.Unlink(ctx, id)
	switch {
	case err == nil:
		return done("Desvinculé tu cuenta y revoqué el token en Multica.")
	case errors.Is(err, linking.ErrPATNotRevoked):
		return done(msgPATNotRevokd)
	case errors.Is(err, linking.ErrNotLinked):
		return failure(err), Result{}, nil
	default:
		res := failure(err)
		res.Content = text(message(err) + " Tu cuenta sigue vinculada.")
		return res, Result{}, nil
	}
}
