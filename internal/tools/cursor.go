package tools

import (
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"strings"
)

// listCursor is the opaque "cursor" of listar_issues. Without a date filter
// it holds the next page number (GET /api/issues has offsets). With a date
// filter it holds the cursor of Multica. The total does not go in the
// cursor: the tool asks Multica for it on every page.
//
// The cursor has no secrets: a page number, a hash of the filters and the
// cursor of Multica (an issue ID and a time). Multica checks its own cursor
// against the query (409 for another query).
type listCursor struct {
	Version int    `json:"v"`
	Mode    string `json:"m"` // cursorOffset, cursorTable or cursorRuns
	Page    int    `json:"p"` // the page that the cursor gives
	Filter  string `json:"f"` // hash of the workspace and the filters
	Multica string `json:"c,omitempty"`
	// From and To are the range of historial_ejecuciones (RFC 3339): a
	// range without hasta ends at the time of page 1.
	From string `json:"a,omitempty"`
	To   string `json:"b,omitempty"`
}

const (
	cursorOffset = "o"
	cursorTable  = "t"
	// cursorRuns is historial_ejecuciones: Multica holds the position of the
	// last run of the page before ("<created_at>|<id>").
	cursorRuns = "r"
	// maxCursor is the maximum length of a cursor of the user.
	maxCursor = 2048
)

func (c listCursor) encode() string {
	b, _ := json.Marshal(c)
	return base64.RawURLEncoding.EncodeToString(b)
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
		(c.Mode != cursorOffset && c.Mode != cursorTable && c.Mode != cursorRuns) ||
		(c.Mode != cursorOffset && c.Multica == "") {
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
