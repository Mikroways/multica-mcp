//go:build contract

// Contract test of the reads of buscar_docs and ver_doc (LABSMW-256) against a
// real Multica: the scope of the private docs, the two cuts of a snippet, and
// the revision of a doc that changes or becomes private.
// Run it with test/contract/run.sh.
package multica_test

import (
	"context"
	"fmt"
	"net/http"
	"os"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/Mikroways/multica-mcp/internal/multica"
)

func TestContractDocs(t *testing.T) {
	base := os.Getenv("MULTICA_CONTRACT_URL")
	code := os.Getenv("MULTICA_CONTRACT_DEV_CODE")
	if base == "" || code == "" {
		t.Skip("MULTICA_CONTRACT_URL and MULTICA_CONTRACT_DEV_CODE are not set (use test/contract/run.sh)")
	}
	ctx := context.Background()
	c := multica.New(base, &http.Client{Timeout: 15 * time.Second}, "contract")
	u := newContractUser(t, c, base, code)
	member := joinAsMember(t, c, base, code, u)

	create := func(title, content, visibility string) string {
		t.Helper()
		var doc struct {
			ID string `json:"id"`
		}
		raw(t, base, http.MethodPost, "/api/docs", u.pat, u.ws,
			map[string]any{"title": title, "content": content, "visibility": visibility}, &doc)
		return doc.ID
	}
	search := func(pat string, f multica.DocSearch) []multica.FoundDoc {
		t.Helper()
		if f.Limit == 0 {
			f.Limit = 50
		}
		docs, err := c.SearchDocs(ctx, pat, u.ws, f)
		if err != nil {
			t.Fatal(err)
		}
		return docs
	}
	ids := func(docs []multica.FoundDoc) []string {
		out := []string{}
		for _, d := range docs {
			out = append(out, d.ID)
		}
		slices.Sort(out)
		return out
	}
	same := func(name string, got []multica.FoundDoc, want ...string) {
		t.Helper()
		slices.Sort(want)
		if !slices.Equal(ids(got), want) {
			t.Errorf("%s: %+v, want %v", name, got, want)
		}
	}
	shared := create("Compartido contrato", "Texto de la vpn", "workspace")
	private := create("Privado contrato", "Otro texto de la vpn", "private")

	t.Run("private docs only on request", func(t *testing.T) {
		same("without private", search(u.pat, multica.DocSearch{Query: "contrato"}), shared)
		docs := search(u.pat, multica.DocSearch{Query: "contrato", Private: true})
		same("with private", docs, shared, private)
		for _, d := range docs {
			if d.Private() != (d.ID == private) || d.Snippet != "" || time.Since(d.UpdatedAt.Time).Abs() > time.Hour {
				t.Errorf("doc %+v", d)
			}
		}
		same("another person", search(member, multica.DocSearch{Query: "contrato", Private: true}), shared)

		got, err := c.GetDoc(ctx, u.pat, u.ws, private)
		if err != nil || !got.Private() || got.Title != "Privado contrato" || got.Content != "Otro texto de la vpn" || got.Revision < 1 {
			t.Errorf("own private doc: %+v %v", got, err)
		}
		if _, err := c.GetDoc(ctx, member, u.ws, private); multica.StatusOf(err) != 404 {
			t.Errorf("private doc of another person: %v", err)
		}
		if got, err := c.GetDoc(ctx, member, u.ws, shared); err != nil || got.Private() {
			t.Errorf("shared doc: %+v %v", got, err)
		}
	})

	t.Run("the snippet is cut at the two ends", func(t *testing.T) {
		const email = "ana.perez@correo.example"
		mention := "[@" + email + "](mention://member/" + u.userID + ")"
		long := strings.Repeat("palabra ", 40)
		// The match is 40 characters after a cut in the first mention, and 80
		// before a cut in the second one.
		start := create("Corte uno", long+mention[:27]+" "+strings.Repeat("x", 18)+" cortecontrato "+long, "workspace")
		end := create("Corte dos", long+"cortecontrato "+strings.Repeat("y", 60)+" "+mention+long, "workspace")
		docs := search(u.pat, multica.DocSearch{Query: "cortecontrato"})
		same("cuts", docs, start, end)
		for _, d := range docs {
			if !strings.HasPrefix(d.Snippet, "...") || !strings.HasSuffix(d.Snippet, "...") || !strings.Contains(d.Snippet, "@corr") {
				t.Errorf("no cut email in the snippet, the test checks nothing: %q", d.Snippet)
			}
			if s := multica.SnippetNames(d.Snippet); strings.Contains(s, "@corr") || !strings.Contains(s, "cortecontrato") {
				t.Errorf("email in the snippet %q", s)
			}
		}
	})

	t.Run("pages", func(t *testing.T) {
		var want, got []string
		for i := range 3 {
			want = append(want, create(fmt.Sprintf("Pagina contrato %d", i), "", "workspace"))
		}
		for offset := range 4 {
			page := search(u.pat, multica.DocSearch{Query: "pagina contrato", Limit: 1, Offset: offset})
			if len(page) != 1 && offset < 3 || len(page) != 0 && offset == 3 {
				t.Errorf("offset %d: %+v", offset, page)
			}
			got = append(got, ids(page)...)
		}
		slices.Sort(want)
		slices.Sort(got)
		if !slices.Equal(got, want) {
			t.Errorf("pages %v, want %v", got, want)
		}
	})

	t.Run("revision", func(t *testing.T) {
		id := create("Revision contrato", "uno", "workspace")
		first, err := c.GetDoc(ctx, u.pat, u.ws, id)
		if err != nil {
			t.Fatal(err)
		}
		// A doc that becomes private keeps its revision and its date: only the
		// visibility of each read tells it.
		raw(t, base, http.MethodPost, "/api/docs/"+id+"/move", u.pat, u.ws, map[string]any{"folder_id": nil, "visibility": "private"}, nil)
		moved, err := c.GetDoc(ctx, u.pat, u.ws, id)
		if err != nil || first.Private() || !moved.Private() || moved.Revision != first.Revision || !moved.UpdatedAt.Equal(first.UpdatedAt.Time) {
			t.Errorf("moved %+v %v, first %+v", moved, err, first)
		}
		raw(t, base, http.MethodPatch, "/api/docs/"+id, u.pat, u.ws, map[string]any{"base_revision": first.Revision, "content": "dos"}, nil)
		edited, err := c.GetDoc(ctx, u.pat, u.ws, id)
		if err != nil || edited.Revision == first.Revision || edited.Content != "dos" {
			t.Errorf("edited %+v %v", edited, err)
		}
	})
}
