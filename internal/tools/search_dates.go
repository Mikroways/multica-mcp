package tools

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/Mikroways/multica-mcp/internal/multica"
)

// Date filter of buscar_issues. The search of Multica v0.14.3 has no dates
// (server/internal/handler/issue.go, SearchIssues), and the text filter of
// the issue table looks only at the title and the number. So the tool reads
// the results of the search and drops the ones out of the range: a date does
// not change where the tool searches.
const (
	// searchBatch is the number of results of one read: the most of Multica.
	searchBatch = 50
	// maxSearched is the most results that one call reads.
	maxSearched = 500
	// defaultSearchBudget is the time for all the reads of one call.
	defaultSearchBudget = 30 * time.Second
)

// searchScan is the result of reading a search with a date filter.
type searchScan struct {
	issues  []multica.FoundIssue // in the range, in the order of Multica
	read    int                  // results that the tool read
	partial bool                 // there can be other results
}

// contains reports whether t is in the range: start <= t < end.
func (r dateRange) contains(t time.Time) bool {
	return !t.IsZero() && !t.Before(r.start) && t.Before(r.end)
}

// scanSearch reads the results of a search, up to maxSearched, and keeps the
// ones in the range of dates.
//
//   - A response that is too large (Multica gives whole descriptions) is read
//     again with half of the results. One result that never fits is skipped.
//   - After budget, no read starts, and a read in progress stops. The scan is
//     partial, or an error if there is no result yet.
//   - Another error of a read is the error of the scan.
//   - The order of Multica can change between 2 reads: an issue counts once.
func scanSearch(ctx context.Context, c *call, f multica.SearchFilter, dates dateRange, budget time.Duration) (searchScan, error) {
	ctx, cancel := context.WithTimeout(ctx, budget)
	defer cancel()
	var s searchScan
	seen := map[string]bool{}
	f.Limit, f.Offset = searchBatch, 0
	for {
		if f.Offset >= maxSearched {
			s.partial = true
			return s, nil
		}
		f.Limit = min(f.Limit, maxSearched-f.Offset)
		page, err := c.api.SearchIssues(ctx, c.pat, c.ws.ID, f)
		switch {
		case errors.Is(err, multica.ErrTooLarge) && f.Limit > 1:
			f.Limit /= 2
		case errors.Is(err, multica.ErrTooLarge):
			s.partial = true
			f.Offset++
			f.Limit = searchBatch
		case err != nil && ctx.Err() != nil && s.read > 0:
			s.partial = true
			return s, nil
		case err != nil:
			return searchScan{}, err
		default:
			s.read += len(page)
			for _, is := range page {
				when := is.UpdatedAt.Time
				if dates.field == "created_at" {
					when = is.CreatedAt.Time
				}
				if !seen[is.ID] && dates.contains(when) {
					s.issues = append(s.issues, is)
				}
				seen[is.ID] = true
			}
			if len(page) < f.Limit {
				return s, nil
			}
			f.Offset += len(page)
		}
		if ctx.Err() != nil {
			if s.read == 0 {
				return searchScan{}, ctx.Err()
			}
			s.partial = true
			return s, nil
		}
	}
}

// searchByDate is buscar_issues with a date. Every page reads the search
// again: the total is of all the pages.
func (h *handlers) searchByDate(ctx context.Context, c *call, s search, pg pager, out *SearchOutput) (*mcp.CallToolResult, error) {
	scan, err := scanSearch(ctx, c, s.filter, s.dates, h.searchBudget)
	if err != nil {
		return nil, err
	}
	pg.total = len(scan.issues)
	out.Total, out.Partial = &pg.total, scan.partial
	advice := "Probá con un texto más preciso o con un proyecto."
	if s.filter.ProjectID != "" {
		advice = "Probá con un texto más preciso."
	}
	switch {
	case !pg.inRange() && scan.partial:
		return plain(fmt.Sprintf("No hay página %d en los %d resultados que leí. Puede haber más. %s", pg.number, scan.read, advice)), nil
	case !pg.inRange():
		return plain(pg.outOfRange()), nil
	case pg.total == 0:
		none := "No encontré issues" + s.open(true) + s.dates.label(true)
		switch {
		case scan.partial:
			none += fmt.Sprintf(" en los %d resultados que leí. Puede haber más. %s", scan.read, advice)
		case s.filter.IncludeClosed:
			none += " para eso."
		default:
			none += " para eso. Pedime buscar también en los cerrados."
		}
		return plain(none), nil
	}

	lo, hi := pg.bounds()
	out.HasNext = pg.rest(hi-lo) > 0
	var b strings.Builder
	b.WriteString("Encontré ")
	if scan.partial {
		b.WriteString("al menos ")
	}
	noun := "issues"
	if pg.total == 1 {
		noun = "issue"
	}
	fmt.Fprintf(&b, "%d %s%s%s.%s", pg.total, noun, s.open(pg.total > 1), s.dates.label(pg.total > 1), pg.title())
	if scan.partial {
		fmt.Fprintf(&b, " Resultado parcial: leí %d resultados de la búsqueda y puede haber más. %s", scan.read, advice)
	}
	s.items(ctx, c, &b, scan.issues[lo:hi], out)
	switch {
	case out.HasNext && scan.partial:
		fmt.Fprintf(&b, "\nHay más. Pedí la página %d.", pg.number+1)
	default:
		b.WriteString(pg.more(hi - lo))
	}
	return plain(b.String()), nil
}
