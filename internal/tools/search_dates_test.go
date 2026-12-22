package tools_test

import (
	"context"
	"fmt"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/Mikroways/multica-mcp/internal/multica"
	"github.com/Mikroways/multica-mcp/internal/multica/multicatest"
	"github.com/Mikroways/multica-mcp/internal/tools"
)

// searchStub is the real client, except for the reads of the search.
type searchStub struct {
	tools.API
	// read answers the read number n (from 1).
	read    func(ctx context.Context, n int, f multica.SearchFilter) ([]multica.FoundIssue, error)
	filters []multica.SearchFilter
}

func (s *searchStub) SearchIssues(ctx context.Context, _, _ string, f multica.SearchFilter) ([]multica.FoundIssue, error) {
	s.filters = append(s.filters, f)
	return s.read(ctx, len(s.filters), f)
}

// foundIssues returns n results from the number first, updated on Dec 8.
func foundIssues(first, n int) []multica.FoundIssue {
	var out []multica.FoundIssue
	for i := first; i < first+n; i++ {
		out = append(out, multica.FoundIssue{MatchSource: "title", Issue: multica.Issue{ID: fmt.Sprintf("i-%d", i),
			Identifier: fmt.Sprintf("MW-%d", i), Title: "Informe", Status: "todo",
			CreatedAt: multica.Time{Time: at(2, 10)}, UpdatedAt: multica.Time{Time: at(8, 12)}}})
	}
	return out
}

// identifiers returns the issues of the structured output, in order.
func identifiers(st map[string]any) string {
	var out []string
	l, _ := st["issues"].([]any)
	for _, it := range l {
		out = append(out, it.(map[string]any)["identificador"].(string))
	}
	return strings.Join(out, " ")
}

const (
	dec7  = "2026-12-07T00:00:00Z"
	dec14 = "2026-12-14T00:00:00Z"
)

// searchDates searches "informe" updated in the week of Dec 7.
func searchDates(t *testing.T, e *env, more map[string]any) (string, bool, map[string]any) {
	t.Helper()
	args := map[string]any{"texto": "informe", "desde": dec7, "hasta": dec14}
	for k, v := range more {
		args[k] = v
	}
	return e.tool(t, "buscar_issues", args)
}

func TestSearchByDate(t *testing.T) {
	e := newIssueEnv(t, mode{})
	add := func(title string, created, updated time.Time, status string) multicatest.Issue {
		return e.fake.AddIssue("ws-1", multicatest.Issue{Title: title, Status: status, CreatedAt: created, UpdatedAt: updated})
	}
	add("Informe A", at(2, 0), at(7, 0), "")                                            // MW-3
	add("Informe B", at(7, 0), at(14, 0), "")                                           // MW-4
	comment := add("Otro", at(8, 0), at(9, 0), "")                                      // MW-5: only in a comment
	add("Informe C", at(14, 0), at(15, 0), "")                                          // MW-6
	add("Informe D", at(6, 23).Add(59*time.Minute), at(13, 23).Add(59*time.Minute), "") // MW-7
	add("Informe E", at(9, 0), at(9, 0), "done")                                        // MW-8
	e.fake.AddComment("ws-1", multicatest.Comment{IssueID: comment.ID, AuthorType: "member", AuthorID: e.user, Content: "Falta el informe"})

	for _, tc := range []struct {
		name  string
		args  map[string]any
		want  string
		first string
	}{
		{"actualizado", nil, "MW-7 MW-3 MW-5", "Encontré 3 issues abiertos actualizados entre 2026-12-07 00:00 UTC y 2026-12-14 00:00 UTC."},
		{"creado", map[string]any{"fecha": "creado"}, "MW-4 MW-5", "Encontré 2 issues abiertos creados entre 2026-12-07 00:00 UTC y 2026-12-14 00:00 UTC."},
		{"zona", map[string]any{"desde": "2026-12-08T21:00:00-03:00", "hasta": "2026-12-09T00:00:01Z"}, "MW-5",
			"Encontré 1 issue abierto actualizado entre 2026-12-09 00:00 UTC y 2026-12-09 00:00 UTC."},
		{"cerrados", map[string]any{"fecha": "creado", "incluir_cerrados": true}, "MW-8 MW-4 MW-5", "Encontré 3 issues creados entre"},
		{"sólo desde", map[string]any{"hasta": "", "desde": dec14}, "MW-6 MW-4", "Encontré 2 issues abiertos actualizados desde 2026-12-14 00:00 UTC."},
	} {
		t.Run(tc.name, func(t *testing.T) {
			text, isErr, st := searchDates(t, e, tc.args)
			if isErr || identifiers(st) != tc.want || st["total"] != float64(len(strings.Fields(tc.want))) || st["parcial"] != nil {
				t.Fatalf("issues %q total %v: %s", identifiers(st), st["total"], text)
			}
			if !strings.HasPrefix(text, tc.first) {
				t.Errorf("text %q", text)
			}
			voiceReady(t, text)
		})
	}
	// The line has the date of the filter, as in listar_issues.
	text, _, _ := searchDates(t, e, map[string]any{"fecha": "creado"})
	contains(t, text, "- MW-4: Informe B (pendiente), creado 2026-12-07 00:00 UTC.")
}

// The rules and the messages of the dates are the ones of listar_issues.
func TestSearchBadDates(t *testing.T) {
	e := newIssueEnv(t, mode{})
	for _, args := range []map[string]any{
		{"desde": "ayer"}, {"hasta": "2026-12-14"}, {"desde": dec14, "hasta": dec7}, {"fecha": "creado"},
		{"fecha": "ambos", "desde": dec7}, {"fecha": "vencimiento", "desde": dec7},
	} {
		want, _, _ := e.tool(t, "listar_issues", args)
		in := map[string]any{"texto": "informe"}
		for k, v := range args {
			in[k] = v
		}
		if text, isErr, _ := e.tool(t, "buscar_issues", in); isErr || text != want {
			t.Errorf("%v: %q, want %q", args, text, want)
		}
	}
	if n := e.fake.Calls(searchRoute); n != 0 {
		t.Errorf("%d searches with a bad date", n)
	}
}

// Without a date, the search is one read and has no total.
func TestSearchWithoutDateIsOneRead(t *testing.T) {
	s := &searchStub{read: func(context.Context, int, multica.SearchFilter) ([]multica.FoundIssue, error) {
		return foundIssues(1, 21), nil
	}}
	e := newIssueEnv(t, mode{search: s})
	_, _, st := e.tool(t, "buscar_issues", map[string]any{"texto": "informe"})
	if want := []multica.SearchFilter{{Query: "informe", Limit: 21}}; !slices.Equal(s.filters, want) {
		t.Errorf("reads %+v", s.filters)
	}
	searchPage(t, st, 1, true)
}

func TestSearchByDatePages(t *testing.T) {
	e := newIssueEnv(t, mode{})
	for i := range 90 { // the even ones are in the range
		day := 8
		if i%2 == 1 {
			day = 2
		}
		e.fake.AddIssue("ws-1", multicatest.Issue{Title: fmt.Sprintf("Informe %d", i), CreatedAt: at(1, 0), UpdatedAt: at(day, 0)})
	}
	seen := map[string]bool{}
	for p, want := range map[int]struct {
		n    int
		next bool
	}{1: {20, true}, 2: {20, true}, 3: {5, false}} {
		text, _, st := searchDates(t, e, map[string]any{"pagina": p})
		if list(st, "issues") != want.n || st["hay_pagina_siguiente"] != want.next || st["total"] != 45.0 || st["pagina"] != float64(p) {
			t.Errorf("page %d: %d issues, %v", p, list(st, "issues"), st["total"])
		}
		for _, id := range strings.Fields(identifiers(st)) {
			if seen[id] {
				t.Errorf("%s is in 2 pages", id)
			}
			seen[id] = true
		}
		contains(t, text, "Encontré 45 issues abiertos actualizados entre")
		if p == 2 {
			contains(t, text, " UTC. Página 2.\n", "\nHay 5 más. Pedí la página 3.")
		}
	}
	text, isErr, st := searchDates(t, e, map[string]any{"pagina": 4})
	if isErr || text != "No hay página 4. La última es la 3." || st["hay_pagina_siguiente"] != false {
		t.Errorf("page 4: %q", text)
	}
}

func TestSearchByDateNoResults(t *testing.T) {
	e := newIssueEnv(t, mode{})
	e.fake.AddIssue("ws-1", multicatest.Issue{Title: "Informe", CreatedAt: at(1, 0)})
	text, _, st := searchDates(t, e, nil)
	if text != "No encontré issues abiertos actualizados entre 2026-12-07 00:00 UTC y 2026-12-14 00:00 UTC para eso. Pedime buscar también en los cerrados." ||
		st["total"] != 0.0 || st["parcial"] != nil {
		t.Errorf("%v %q", st, text)
	}
	text, _, _ = searchDates(t, e, map[string]any{"incluir_cerrados": true})
	if text != "No encontré issues actualizados entre 2026-12-07 00:00 UTC y 2026-12-14 00:00 UTC para eso." {
		t.Errorf("text %q", text)
	}
}

const (
	partial500 = "Resultado parcial: leí 500 resultados de la búsqueda y puede haber más. Probá con un texto más preciso o con un proyecto."
	noShorter  = "rango más corto"
)

// The tool reads at most 500 results.
func TestSearchByDateLimit(t *testing.T) {
	e := newIssueEnv(t, mode{})
	e.fake.AddIssue("ws-1", multicatest.Issue{Title: "Informe viejo", CreatedAt: at(8, 0)}) // after 500 results
	for i := range 520 {
		e.fake.AddIssue("ws-1", multicatest.Issue{Title: fmt.Sprintf("Informe %d", i), CreatedAt: at(2, 0)})
	}
	text, isErr, st := searchDates(t, e, nil)
	if isErr || st["parcial"] != true || st["total"] != 0.0 || e.fake.Calls(searchRoute) != 10 {
		t.Fatalf("%d reads, %v: %q", e.fake.Calls(searchRoute), st, text)
	}
	// It does not say that there are none.
	if text != "No encontré issues abiertos actualizados entre 2026-12-07 00:00 UTC y 2026-12-14 00:00 UTC en los 500 resultados que leí. "+
		"Puede haber más. Probá con un texto más preciso o con un proyecto." {
		t.Errorf("text %q", text)
	}
	e.fake.AddIssue("ws-1", multicatest.Issue{Title: "Informe nuevo", CreatedAt: at(9, 0)})
	text, _, st = searchDates(t, e, nil)
	if st["parcial"] != true || st["total"] != 1.0 {
		t.Errorf("structured %v", st)
	}
	contains(t, text, "Encontré al menos 1 issue abierto actualizado entre 2026-12-07 00:00 UTC y 2026-12-14 00:00 UTC. "+partial500+"\n"+fixedLine)
	text, _, st = searchDates(t, e, map[string]any{"pagina": 2})
	if st["parcial"] != true || text != "No hay página 2 en los 500 resultados que leí. Puede haber más. Probá con un texto más preciso o con un proyecto." {
		t.Errorf("page 2: %q", text)
	}
	// With a project, it does not ask for a project.
	for i := range 510 {
		e.fake.AddIssue("ws-1", multicatest.Issue{Title: fmt.Sprintf("Informe P%d", i), ProjectID: "proj-1", CreatedAt: at(9, 0)})
	}
	text, _, _ = searchDates(t, e, map[string]any{"proyecto": "multica"})
	contains(t, text, "Encontré al menos 500 issues abiertos", " Probá con un texto más preciso.\n", "\nHay más. Pedí la página 2.")
	if strings.Contains(text, noShorter) {
		t.Errorf("a shorter range does not help: %q", text)
	}
}

// Multica gives the whole descriptions: 50 results can be too large for the
// client. The tool asks for fewer and gives the same answer.
func TestSearchByDateLargeDescriptions(t *testing.T) {
	e := newIssueEnv(t, mode{})
	for i := range 60 {
		e.fake.AddIssue("ws-1", multicatest.Issue{Title: fmt.Sprintf("Informe %d", i), Description: strings.Repeat("d", 60000), CreatedAt: at(8, 0)})
	}
	text, isErr, st := searchDates(t, e, nil)
	if isErr || st["total"] != 60.0 || st["parcial"] != nil {
		t.Fatalf("error %v, total %v, partial %v: %.200s", isErr, st["total"], st["parcial"], text)
	}
}

// The scan does not keep the descriptions: 500 large issues do not fill the
// memory of the server.
func TestSearchByDateDropsDescriptions(t *testing.T) {
	heap := func() uint64 {
		runtime.GC()
		var m runtime.MemStats
		runtime.ReadMemStats(&m)
		return m.HeapAlloc
	}
	var before, after uint64
	s := &searchStub{read: func(_ context.Context, n int, f multica.SearchFilter) ([]multica.FoundIssue, error) {
		switch n {
		case 1:
			before = heap()
		case 10: // the scan has the results of 9 reads
			after = heap()
		}
		page := foundIssues(f.Offset, f.Limit)
		for i := range page {
			page[i].Description = strings.Repeat("d", 60_000)
		}
		return page, nil
	}}
	e := newIssueEnv(t, mode{search: s})
	if _, isErr, st := searchDates(t, e, nil); isErr || st["total"] != 500.0 || after == 0 {
		t.Fatalf("total %v, %d reads", st["total"], len(s.filters))
	}
	if grown := int64(after) - int64(before); grown > 5<<20 {
		t.Errorf("the scan keeps %d MB, want less than 5", grown>>20)
	}
}

// After a large response, the reads grow again: a few large issues do not
// make one read per result.
func TestSearchByDateReadsGrowAgain(t *testing.T) {
	s := &searchStub{read: func(_ context.Context, _ int, f multica.SearchFilter) ([]multica.FoundIssue, error) {
		if f.Offset == 0 && f.Limit > 1 { // the first 2 do not fit together
			return nil, multica.ErrTooLarge
		}
		return foundIssues(f.Offset, min(f.Limit, 400-f.Offset)), nil
	}}
	e := newIssueEnv(t, mode{search: s})
	_, _, st := searchDates(t, e, nil)
	if st["total"] != 400.0 || st["parcial"] != nil || len(s.filters) > 35 {
		t.Fatalf("%d reads, total %v, partial %v", len(s.filters), st["total"], st["parcial"])
	}
}

func TestSearchByDateNothingFits(t *testing.T) {
	s := &searchStub{read: func(_ context.Context, _ int, f multica.SearchFilter) ([]multica.FoundIssue, error) {
		if f.Offset == 0 {
			return nil, multica.ErrTooLarge
		}
		return nil, nil
	}}
	e := newIssueEnv(t, mode{search: s})
	text, isErr, st := searchDates(t, e, nil)
	if isErr || st["parcial"] != true || text != "No pude leer los resultados: son muy grandes. Probá con un texto más preciso o con un proyecto." {
		t.Fatalf("%v: %q", st, text)
	}
}

// One result that never fits is skipped: the answer is partial.
func TestSearchByDateResultTooLarge(t *testing.T) {
	s := &searchStub{read: func(_ context.Context, _ int, f multica.SearchFilter) ([]multica.FoundIssue, error) {
		if f.Offset <= 2 && f.Offset+f.Limit > 2 { // the third one
			return nil, fmt.Errorf("x: %w", multica.ErrTooLarge)
		}
		all := foundIssues(0, 10)
		return all[min(f.Offset, 10):min(f.Offset+f.Limit, 10)], nil
	}}
	e := newIssueEnv(t, mode{search: s})
	text, isErr, st := searchDates(t, e, nil)
	if isErr || identifiers(st) != "MW-0 MW-1 MW-3 MW-4 MW-5 MW-6 MW-7 MW-8 MW-9" || st["parcial"] != true {
		t.Fatalf("%v: %q", identifiers(st), text)
	}
}

func TestSearchByDateTimeLimit(t *testing.T) {
	t.Run("entre 2 lecturas", func(t *testing.T) {
		s := &searchStub{read: func(_ context.Context, n int, _ multica.SearchFilter) ([]multica.FoundIssue, error) {
			time.Sleep(300 * time.Millisecond)
			return foundIssues(n*100, 50), nil
		}}
		e := newIssueEnv(t, mode{search: s, budget: 200 * time.Millisecond})
		text, isErr, st := searchDates(t, e, nil)
		if isErr || len(s.filters) != 1 || st["parcial"] != true || st["total"] != 50.0 {
			t.Fatalf("%d reads, %v: %q", len(s.filters), st["total"], text)
		}
		contains(t, text, "Encontré al menos 50 issues", "Resultado parcial: leí 50 resultados de la búsqueda y puede haber más.")
	})
	t.Run("en una lectura", func(t *testing.T) {
		s := &searchStub{read: func(ctx context.Context, n int, _ multica.SearchFilter) ([]multica.FoundIssue, error) {
			if n == 1 {
				return foundIssues(100, 50), nil
			}
			<-ctx.Done()
			return nil, &multica.APIError{Method: "GET", Path: "/x", Status: 503}
		}}
		e := newIssueEnv(t, mode{search: s, budget: 200 * time.Millisecond})
		if text, isErr, st := searchDates(t, e, nil); isErr || st["parcial"] != true || st["total"] != 50.0 {
			t.Fatalf("%v: %q", st, text)
		}
	})
	// Without any result there is nothing to show: it is an error.
	t.Run("en la primera lectura", func(t *testing.T) {
		s := &searchStub{read: func(ctx context.Context, _ int, _ multica.SearchFilter) ([]multica.FoundIssue, error) {
			<-ctx.Done()
			return nil, &multica.APIError{Method: "GET", Path: "/x", Status: 503}
		}}
		e := newIssueEnv(t, mode{search: s, budget: 100 * time.Millisecond})
		if text, isErr, _ := searchDates(t, e, nil); !isErr || text != "Multica no responde. Probá en un rato." {
			t.Fatalf("%v: %q", isErr, text)
		}
	})
}

// A read that fails is the usual error, not a short total.
func TestSearchByDateReadFails(t *testing.T) {
	s := &searchStub{read: func(_ context.Context, n int, _ multica.SearchFilter) ([]multica.FoundIssue, error) {
		if n == 2 {
			return nil, &multica.APIError{Method: "GET", Path: "/api/issues/search", Status: 500}
		}
		return foundIssues(n*100, 50), nil
	}}
	e := newIssueEnv(t, mode{search: s})
	text, isErr, st := searchDates(t, e, nil)
	if !isErr || text != "Multica no responde. Probá en un rato." || list(st, "issues") > 0 || st["total"] != nil {
		t.Fatalf("error %v, %v: %q", isErr, st, text)
	}
}

// The order of Multica can change between 2 reads: an issue counts once. If
// one repeats, another can be missing: the total is not exact.
func TestSearchByDateRepeatedIssue(t *testing.T) {
	s := &searchStub{read: func(_ context.Context, n int, _ multica.SearchFilter) ([]multica.FoundIssue, error) {
		if n == 1 {
			return foundIssues(1, 50), nil
		}
		return foundIssues(50, 3), nil // MW-50 again
	}}
	e := newIssueEnv(t, mode{search: s})
	text, _, st := searchDates(t, e, map[string]any{"pagina": 3})
	contains(t, text, "Encontré al menos 52 issues", "leí 52 resultados")
	if st["parcial"] != true || st["total"] != 52.0 || identifiers(st) != "MW-41 MW-42 MW-43 MW-44 MW-45 MW-46 MW-47 MW-48 MW-49 MW-50 MW-51 MW-52" {
		t.Fatalf("total %v: %s", st["total"], identifiers(st))
	}
	if len(s.filters) != 2 || s.filters[1].Offset != 50 || s.filters[0].Limit != 50 {
		t.Errorf("reads %+v", s.filters)
	}
}
