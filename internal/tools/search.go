package tools

import (
	"context"
	"fmt"
	"strings"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/Mikroways/multica-mcp/internal/multica"
)

// maxSearch is the maximum number of characters of a search text.
const maxSearch = 200

// SearchInput is the input of buscar_issues.
type SearchInput struct {
	Workspace string `json:"workspace,omitempty" jsonschema:"Nombre o slug del workspace. Opcional si tenés uno solo o ya elegiste uno."`
	Texto     string `json:"texto" jsonschema:"Qué buscar: palabras, parte del título o el identificador (MW-12). Hasta 200 caracteres."`
	Proyecto  string `json:"proyecto,omitempty" jsonschema:"Nombre del proyecto. Opcional."`
	Cerrados  bool   `json:"incluir_cerrados,omitempty" jsonschema:"true para buscar también en los issues hechos y cancelados. Por defecto, false."`
	Pagina    *int   `json:"pagina,omitempty" jsonschema:"Número de página, desde 1. Por defecto 1. Cada página trae hasta 20."`
}

// OpenPage holds the page fields of a list without total.
type OpenPage struct {
	Number  int  `json:"pagina" jsonschema:"Número de la página que trae esta respuesta."`
	HasNext bool `json:"hay_pagina_siguiente" jsonschema:"true si hay una página siguiente."`
}

// FoundItem is one result in the structured output of buscar_issues.
type FoundItem struct {
	IssueItem
	MatchSource string `json:"coincide_en" jsonschema:"Dónde está el texto: title, description o comment."`
}

// SearchOutput is the structured output of buscar_issues: one page.
// Multica gives no total.
type SearchOutput struct {
	WorkspaceID string `json:"workspace_id"`
	OpenPage
	Issues []FoundItem `json:"issues"`
}

func registerSearch(s *mcp.Server, h *handlers) {
	mcp.AddTool(s, &mcp.Tool{
		Name:  "buscar_issues",
		Title: "Buscar issues",
		Description: "Busca issues de Multica por texto, título o identificador. " +
			"Busca en el título, la descripción y los comentarios. Por defecto, sólo los abiertos. " +
			"Filtro opcional: proyecto. Hasta 20 por página; para ver más, pedí la página siguiente. No cambia nada.",
		Annotations: &mcp.ToolAnnotations{ReadOnlyHint: true, OpenWorldHint: new(true)},
	}, h.searchIssues)
}

// searchText is the text to search: one line, without control or format
// characters. ok is false when the text is too long.
func searchText(in string) (string, bool) {
	s := cleanN(in, len(in)+1) // cleanN cuts at n characters: this n never cuts
	return s, len([]rune(s)) <= maxSearch
}

func (h *handlers) searchIssues(ctx context.Context, req *mcp.CallToolRequest, in SearchInput) (*mcp.CallToolResult, SearchOutput, error) {
	var out SearchOutput
	res, err := h.run(ctx, req, "buscar_issues", in.Workspace, func(ctx context.Context, c *call) (*mcp.CallToolResult, error) {
		text, ok := searchText(in.Texto)
		switch {
		case text == "":
			return nil, question("¿Qué querés buscar?", nil)
		case !ok:
			return nil, question(fmt.Sprintf("La búsqueda es muy larga. Usá hasta %d caracteres.", maxSearch), nil)
		}
		pg := newPager(in.Pagina)
		out = SearchOutput{WorkspaceID: c.ws.ID, OpenPage: OpenPage{Number: pg.number}, Issues: []FoundItem{}}
		if pg.number < 1 {
			return plain(pg.outOfRange()), nil
		}
		if pg.number > maxPage {
			return plain(searchOutOfRange(pg.number)), nil
		}
		// Multica v0.14.3 makes the pages (limit, offset) but gives no total:
		// one more result tells if there is a next page.
		filter := multica.SearchFilter{Query: text, IncludeClosed: in.Cerrados, Limit: maxItems + 1, Offset: pg.offset()}
		var who string
		if strings.TrimSpace(in.Proyecto) != "" {
			p, err := c.resolveProject(ctx, in.Proyecto)
			if err != nil {
				return nil, err
			}
			filter.ProjectID = p.ID
			who = ", del proyecto " + clean(p.Name)
		}
		found, err := c.api.SearchIssues(ctx, c.pat, c.ws.ID, filter)
		if err != nil {
			return nil, err
		}
		if len(found) == 0 {
			if pg.number > 1 {
				return plain(searchOutOfRange(pg.number)), nil
			}
			if in.Cerrados {
				return plain("No encontré issues para eso."), nil
			}
			return plain("No encontré issues abiertos para eso. Puedo buscar también en los cerrados."), nil
		}
		out.HasNext = len(found) > maxItems
		found = found[:min(len(found), maxItems)]

		var b strings.Builder
		b.WriteString(searchCount(pg.offset()+len(found), out.HasNext, in.Cerrados))
		if pg.number > 1 {
			fmt.Fprintf(&b, " Página %d.", pg.number)
		}
		// The text of the user and the names of Multica go after the fixed
		// line, so they cannot look like an instruction of the server.
		fmt.Fprintf(&b, "\n%s\nWorkspace: %s%s. Búsqueda: %s.", untrustedHeader, clean(c.ws.Name), who, clean(text))
		for _, is := range found {
			out.Issues = append(out.Issues, FoundItem{
				IssueItem:   IssueItem{ID: is.ID, Identifier: is.Identifier, Title: clean(is.Title), Status: is.Status},
				MatchSource: is.MatchSource,
			})
			fmt.Fprintf(&b, "\n- %s: %s (%s)", clean(is.Identifier), clean(is.Title), issueStatus(is.Issue))
		}
		if out.HasNext {
			fmt.Fprintf(&b, "\nHay más. Pedí la página %d.", pg.number+1)
		}
		return plain(b.String()), nil
	})
	return res, out, err
}

// searchCount is the first sentence: the issues up to this page. With a next
// page, the count is "más de N": the search gives no total.
func searchCount(n int, more, closed bool) string {
	word, label := "issues", " abiertos"
	if n == 1 {
		word, label = "issue", " abierto"
	}
	if closed {
		label = ""
	}
	if more {
		return fmt.Sprintf("Encontré más de %d %s%s.", n, word, label)
	}
	return fmt.Sprintf("Encontré %d %s%s.", n, word, label)
}

// searchOutOfRange is the line for a page after the last one. The search
// gives no total, so the line does not say which page is the last.
func searchOutOfRange(n int) string {
	return fmt.Sprintf("No hay página %d para esa búsqueda. Pedí la página 1.", n)
}
