package tools

import (
	"context"
	"fmt"
	"strings"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/Mikroways/multica-mcp/internal/multica"
)

// WorkspaceItem is one workspace in the structured output.
type WorkspaceItem struct {
	ID   string `json:"id"`
	Name string `json:"nombre"`
	Slug string `json:"slug"`
}

// WorkspaceList is the structured output of listar_workspaces.
type WorkspaceList struct {
	Workspaces []WorkspaceItem `json:"workspaces"`
}

func registerWorkspaces(s *mcp.Server, h *handlers) {
	mcp.AddTool(s, &mcp.Tool{
		Name:        "listar_workspaces",
		Title:       "Listar workspaces",
		Description: "Lista tus workspaces de Multica. No cambia nada.",
		Annotations: &mcp.ToolAnnotations{ReadOnlyHint: true, OpenWorldHint: new(true)},
	}, h.listWorkspaces)
}

func (h *handlers) listWorkspaces(ctx context.Context, req *mcp.CallToolRequest, _ NoInput) (*mcp.CallToolResult, WorkspaceList, error) {
	id, err := identity(req)
	if err != nil {
		return nil, WorkspaceList{}, err
	}
	var ws []multica.Workspace
	err = h.links.WithPAT(ctx, id, func(ctx context.Context, pat string) error {
		var err error
		ws, err = h.links.Multica().ListWorkspaces(ctx, pat)
		return err
	})
	if err != nil {
		return failure(err), WorkspaceList{}, nil
	}

	out := WorkspaceList{Workspaces: make([]WorkspaceItem, 0, len(ws))}
	for _, w := range ws {
		out.Workspaces = append(out.Workspaces, WorkspaceItem{ID: w.ID, Name: w.Name, Slug: w.Slug})
	}
	var b strings.Builder
	switch len(ws) {
	case 0:
		b.WriteString("No tenés workspaces.")
	case 1:
		b.WriteString("Tenés 1 workspace.")
	default:
		fmt.Fprintf(&b, "Tenés %d workspaces.", len(ws))
	}
	if len(ws) > 0 {
		b.WriteString("\n" + untrustedHeader)
	}
	for i, w := range ws {
		if i == maxItems {
			fmt.Fprintf(&b, "\ny %d más.", len(ws)-maxItems)
			break
		}
		fmt.Fprintf(&b, "\n- %s (%s)", clean(w.Name), clean(w.Slug))
	}
	return &mcp.CallToolResult{Content: text(b.String())}, out, nil
}
