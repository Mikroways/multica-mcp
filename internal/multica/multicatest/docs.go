package multicatest

import (
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"
)

// Docs, as in Multica v0.19.1 (doc_search.go, doc.go, doc_access.go).

// Doc is a doc of the fake server. With OwnerID, it is private and only that
// person sees it. A zero Revision is 1.
type Doc struct {
	ID, Title, Content, OwnerID string
	Revision                    int64
	UpdatedAt                   time.Time
}

// SetDoc adds a doc, or replaces the one with the same ID.
func (s *Server) SetDoc(ws string, doc Doc) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if doc.Revision == 0 {
		doc.Revision = 1
	}
	d := s.dirLocked(ws)
	if i := slices.IndexFunc(d.docs, func(o Doc) bool { return o.ID == doc.ID }); i >= 0 {
		d.docs[i] = doc
		return
	}
	d.docs = append(d.docs, doc)
}

func (s *Server) registerDocs(mux *http.ServeMux) {
	mux.HandleFunc("GET /api/docs/search", s.docAuth(s.searchDocs))
	mux.HandleFunc("GET /api/docs/{id}", s.docAuth(s.getDoc))
}

// docAuth is wsAuth for a handler that needs the user.
func (s *Server) docAuth(next func(http.ResponseWriter, *http.Request, *user, *directory)) http.HandlerFunc {
	return s.auth(func(w http.ResponseWriter, r *http.Request, u *user, _ string) {
		s.wsAuth(func(w http.ResponseWriter, r *http.Request, d *directory) { next(w, r, u, d) })(w, r)
	})
}

// DocOwner, DocAuthor and DocFolder are values of a doc that no tool gives.
const (
	DocOwner  = "SECRET-DOC-OWNER"
	DocAuthor = "SECRET-DOC-AUTHOR"
	DocFolder = "SECRET-DOC-FOLDER"
)

// docJSON is a doc without its content.
func docJSON(doc Doc) map[string]any {
	m := map[string]any{"id": doc.ID, "folder_id": DocFolder, "title": doc.Title, "position": nil, "revision": doc.Revision,
		"version_count": doc.Revision, "visibility": "workspace", "owner_id": nil, "created_by_type": "member", "created_by_id": DocAuthor,
		"updated_by_type": "member", "updated_by_id": DocAuthor, "updated_at": doc.UpdatedAt.Format(time.RFC3339)}
	if doc.OwnerID != "" {
		m["visibility"], m["owner_id"] = "private", DocOwner
	}
	return m
}

func (s *Server) searchDocs(w http.ResponseWriter, r *http.Request, u *user, d *directory) {
	q := r.URL.Query()
	text, scope := strings.ToLower(strings.TrimSpace(q.Get("q"))), q.Get("scope")
	if text == "" {
		writeError(w, http.StatusBadRequest, "q parameter is required")
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	var inTitle, inContent []map[string]any
	for _, doc := range d.docs {
		private := doc.OwnerID != ""
		switch {
		case private && (doc.OwnerID != u.id || scope == "workspace"), !private && scope == "private":
			continue
		}
		row := docJSON(doc)
		if strings.Contains(strings.ToLower(doc.Title), text) {
			row["match_source"] = "title"
			inTitle = append(inTitle, row)
		} else if strings.Contains(strings.ToLower(doc.Content), text) {
			row["match_source"], row["matched_snippet"] = "content", snippet(doc.Content, text)
			inContent = append(inContent, row)
		}
	}
	rows := append(inTitle, inContent...)
	offset, _ := strconv.Atoi(q.Get("offset"))
	limit, _ := strconv.Atoi(q.Get("limit"))
	rows = rows[min(offset, len(rows)):]
	rows = rows[:min(limit, 50, len(rows))]
	writeJSON(w, http.StatusOK, map[string]any{"docs": append([]map[string]any{}, rows...)})
}

// snippet is extractSnippet of Multica (issue.go) for a phrase in the content:
// 40 characters before it and 80 after it.
func snippet(content, phrase string) string {
	runes := []rune(content)
	at := len([]rune(content[:strings.Index(strings.ToLower(content), phrase)]))
	start, end := max(0, at-40), min(len(runes), at+len([]rune(phrase))+80)
	out := string(runes[start:end])
	if start > 0 {
		out = "..." + out
	}
	if end < len(runes) {
		out += "..."
	}
	return out
}

func (s *Server) getDoc(w http.ResponseWriter, r *http.Request, u *user, d *directory) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, doc := range d.docs {
		if doc.ID == r.PathValue("id") && (doc.OwnerID == "" || doc.OwnerID == u.id) {
			row := docJSON(doc)
			row["content"] = doc.Content
			writeJSON(w, http.StatusOK, row)
			return
		}
	}
	writeError(w, http.StatusNotFound, "doc not found")
}
