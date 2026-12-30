package tools

import (
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"strings"
)

// listCursor is the opaque "cursor" of the tools with pages, and of the parts
// of ver_doc. In listar_issues without a date filter it holds the next page
// number (GET /api/issues has offsets). With a date filter it holds the cursor
// of Multica. The total does not go in the cursor: the tool asks Multica for it
// on every page.
//
// The cursor has no secrets: a page number, a hash of the filters, the
// revision of a doc and the cursor of Multica (an issue ID and a time). Multica
// checks its own cursor against the query (409 for another query).
//
// The cursor has no signature and gives no permission: every page reads with
// the token of the user.
type listCursor struct {
	Version int    `json:"v"`
	Mode    string `json:"m"` // cursorOffset, cursorTable, cursorRuns or cursorDoc
	Page    int    `json:"p"` // the page that the cursor gives
	Filter  string `json:"f"` // hash of the workspace and the filters
	Multica string `json:"c,omitempty"`
	// From and To are the range of historial_ejecuciones (RFC 3339): a
	// range without hasta ends at the time of page 1.
	From string `json:"a,omitempty"`
	To   string `json:"b,omitempty"`
	// Revision is the revision of the doc of ver_doc in the part before.
	Revision int64 `json:"r,omitempty"`
}

const (
	cursorOffset = "o"
	cursorTable  = "t"
	// cursorRuns is historial_ejecuciones: Multica holds the position of the
	// last run of the page before ("<created_at>|<id>").
	cursorRuns = "r"
	// cursorDoc is ver_doc: Page is the next part.
	cursorDoc = "d"
	// maxCursor is the maximum length of a cursor of the user.
	maxCursor = 2048
)

func (c listCursor) encode() string {
	b, _ := json.Marshal(c)
	return base64.RawURLEncoding.EncodeToString(b)
}

// complete reports whether the mode is known and has its values.
func (c listCursor) complete() bool {
	switch c.Mode {
	case cursorOffset:
		return true
	case cursorTable, cursorRuns:
		return c.Multica != ""
	case cursorDoc:
		return c.Revision > 0
	}
	return false
}

// decodeCursor reads a cursor. ok is false for a bad cursor.
func decodeCursor(s string) (listCursor, bool) {
	var c listCursor
	s = strings.TrimSpace(s)
	if len(s) > maxCursor {
		return c, false
	}
	b, err := base64.RawURLEncoding.DecodeString(s)
	if err != nil || json.Unmarshal(b, &c) != nil || c.Version != 1 || c.Page < 2 || c.Page > maxPage ||
		!c.complete() {
		return listCursor{}, false
	}
	return c, true
}

// filterHash identifies a query: the workspace and the resolved filters.
func filterHash(parts ...string) string {
	h := sha256.New()
	for _, p := range parts {
		h.Write([]byte(p))
		h.Write([]byte{0})
	}
	return hex.EncodeToString(h.Sum(nil)[:12])
}

// badCursor and otherCursor are new values: the SDK writes the structured
// output into the result.
func badCursor() *ask { return question("Ese cursor no sirve. Pedí la página 1.", nil) }

func otherCursor() *ask {
	return question("Ese cursor es de otra consulta. Mandá los mismos filtros o pedí la página 1.", nil)
}

// cursorPager returns the pager of a list whose only page parameter is the
// cursor. hash is the filterHash of the list. No cursor is page 1.
func cursorPager(in, hash string) (pager, error) {
	if strings.TrimSpace(in) == "" {
		return pager{number: 1}, nil
	}
	cur, ok := decodeCursor(in)
	switch {
	case !ok:
		return pager{}, badCursor()
	case cur.Filter != hash || cur.Mode != cursorOffset:
		return pager{}, otherCursor()
	}
	return pager{number: cur.Page}, nil
}

// next writes the last line of a page that shows shown elements and returns
// the cursor of the next page. On the last page it writes nothing.
func (p pager) next(b *strings.Builder, shown int, hash string) string {
	rest := p.rest(shown)
	if rest == 0 {
		return ""
	}
	fmt.Fprintf(b, "\nHay %d más. Pedí la página %d con el cursor.", rest, p.number+1)
	return listCursor{Version: 1, Mode: cursorOffset, Page: p.number + 1, Filter: hash}.encode()
}
