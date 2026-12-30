package multica_test

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/Mikroways/multica-mcp/internal/multica"
)

// The issue table can go by creation date: an update during the read does not
// move an issue to another page.
func TestIssueTableRowsByCreation(t *testing.T) {
	w, c := wireServer(t, map[string]route{"POST /api/issues/table/rows": {200, `{"total":0,"rows":[],"next_cursor":null}`}})
	if _, err := c.IssueTableRows(context.Background(), "mul_x", "ws-1", multica.TableQuery{Sort: "created_at"}, 50, ""); err != nil {
		t.Fatal(err)
	}
	_, _, _, body := w.last()
	jsonEqual(t, body, `{"query":{"scope":{"kind":"workspace"},"filters":{},"sort":{"field":"created_at","direction":"desc"}},
"group":{"kind":"none"},"hierarchy":{"enabled":false},"page":{"limit":50}}`)
}

func TestIssueTableCreatorFacet(t *testing.T) {
	w, c := wireServer(t, map[string]route{"POST /api/issues/table/facets": {200,
		`{"total":3,"facets":[{"kind":"creator","values":[{"key":"agent:a-1","count":1},{"key":"member:u-1","count":2}]}]}`}})
	got, err := c.IssueTableFacets(context.Background(), "mul_x", "ws-1", multica.TableQuery{}, "creator")
	want := []multica.FacetCount{{Key: "agent:a-1", Count: 1}, {Key: "member:u-1", Count: 2}}
	if err != nil || !reflect.DeepEqual(got.Creator, want) {
		t.Fatalf("creator %+v %v", got, err)
	}
	_, _, _, body := w.last()
	if f, _ := json.Marshal(body["facets"]); string(f) != `[{"kind":"creator"}]` {
		t.Errorf("facets %s", f)
	}
}

// CommentAuthors keeps who, the type and when, and nothing of the text.
func TestCommentAuthors(t *testing.T) {
	for _, truncated := range []bool{false, true} {
		var query url.Values
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			query = r.URL.Query()
			if truncated {
				w.Header().Set("X-Comments-Truncated", "true")
			}
			fmt.Fprint(w, `[{"id":"c-1","type":"comment","author_type":"member","author_id":"u-1","content":"SECRET","created_at":"2026-12-08T10:00:00Z"},
{"id":"c-2","author_type":"member","author_id":"u-1","content":"","created_at":"2026-12-08T11:00:00Z","deleted_at":"2026-12-08T12:00:00Z"},
{"id":"c-3","type":"system","author_type":"agent","author_id":"a-1","content":"SECRET","created_at":"2026-12-08T13:00:00Z"}]`)
		}))
		c := multica.New(srv.URL, nil, "test")
		from := time.Date(2026, 12, 7, 0, 0, 0, 0, time.FixedZone("ART", -3*3600))
		got, more, err := c.CommentAuthors(context.Background(), "mul_x", "ws-1", "i-1", from)
		srv.Close()
		if err != nil || more != truncated || len(got) != 2 {
			t.Fatalf("comments %+v, more %v, %v", got, more, err)
		}
		if got[0].AuthorType != "member" || got[0].AuthorID != "u-1" || got[1].AuthorType != "agent" || got[1].AuthorID != "a-1" ||
			got[0].Type != "comment" || got[1].Type != "system" ||
			!got[0].CreatedAt.Equal(time.Date(2026, 12, 8, 10, 0, 0, 0, time.UTC)) {
			t.Errorf("comments %+v", got)
		}
		if strings.Contains(fmt.Sprintf("%+v", got), "SECRET") {
			t.Errorf("the client keeps the text: %+v", got)
		}
		// since is exclusive: from is in the range. summary: Multica cuts the texts.
		if query.Get("since") != "2026-12-07T02:59:59.999999Z" || query.Get("summary") != "true" || query.Has("recent") {
			t.Errorf("query %v", query)
		}
	}
}
