package multica

import (
	"context"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"strings"
)

// Docs, as in Multica v0.19.1 (doc_search.go, doc.go). The structs are
// allow-lists: Multica also sends the owner, the authors and the folder.

// docShared is the visibility of a doc that all the workspace can read.
const docShared = "workspace"

// Doc is a doc with its whole content. Revision changes with each edition. It
// does not change when the doc becomes private (doc.sql, MoveDoc).
type Doc struct {
	ID         string `json:"id"`
	Title      string `json:"title"`
	Visibility string `json:"visibility"`
	Revision   int64  `json:"revision"`
	UpdatedAt  Time   `json:"updated_at"`
	Content    string `json:"content"`
}

// Private reports whether only the user can read the doc. Multica never sends
// the private doc of another person. An unknown visibility is private.
func (d Doc) Private() bool { return d.Visibility != docShared }

// FoundDoc is one result of SearchDocs. Snippet is the text around the match,
// or "" when the match is in the title. Multica cuts it at the two ends
// (issue.go, extractSnippet): show it with SnippetNames.
type FoundDoc struct {
	ID         string `json:"id"`
	Title      string `json:"title"`
	Visibility string `json:"visibility"`
	UpdatedAt  Time   `json:"updated_at"`
	Snippet    string `json:"matched_snippet"`
}

// Private is Doc.Private.
func (d FoundDoc) Private() bool { return d.Visibility != docShared }

// DocSearch is the query of SearchDocs. With Private, the search also reads
// the private docs of the user. Limit is 1 to 50.
type DocSearch struct {
	Query         string
	Private       bool
	Limit, Offset int
}

// SearchDocs searches a text in the title and the content of the docs, first
// the matches in the title. Multica gives no total.
func (c *Client) SearchDocs(ctx context.Context, bearer, workspace string, f DocSearch) ([]FoundDoc, error) {
	// Without a scope, Multica also searches the private docs of a person
	// (doc_access.go, parseDocScope).
	scope := docShared
	if f.Private {
		scope = "all"
	}
	q := url.Values{"q": {f.Query}, "scope": {scope}, "limit": {strconv.Itoa(f.Limit)}, "offset": {strconv.Itoa(f.Offset)}}
	var out struct {
		Docs []FoundDoc `json:"docs"`
	}
	const route = "/api/docs/search"
	err := c.send(ctx, c.ws(http.MethodGet, route, route+"?"+q.Encode(), bearer, workspace), nil, &out)
	return out.Docs, err
}

// GetDoc returns a doc. The text can be some seconds old while a person edits
// it: flush=true gives the last text, but it makes Multica save the edition.
func (c *Client) GetDoc(ctx context.Context, bearer, workspace, id string) (Doc, error) {
	var out Doc
	err := c.send(ctx, c.ws(http.MethodGet, "/api/docs/{id}", "/api/docs/"+esc(id), bearer, workspace), nil, &out)
	return out, err
}

// An email in a cut text. Unlike emailRe, the brackets, the quotes and the "\"
// of a mention are not a part of the email, so the mention stays whole.
const (
	notInDomain = `\s<>(),;:\[\]"\\`
	notInEmail  = notInDomain + `@＠﹫`
)

var (
	// The part before the "@" needs one character that is not a dot.
	cutEmailRe = regexp.MustCompile(`([^` + notInEmail + `]*[^.` + notInEmail + `][^` + notInEmail + `]*)[@＠﹫][^` + notInDomain + `]+`)
	// cutDomainRe is the end of an email at the start of the text.
	cutDomainRe = regexp.MustCompile(`^[@＠﹫][^` + notInEmail + `]*\.[^` + notInEmail + `]+($|[` + notInDomain + `])`)
)

// SnippetNames applies the rule of PersonName to all the emails of the snippet
// of a search, also the written ones. Multica cuts a snippet at the two ends:
// a mention that lost its start is not a mention, and MentionNames keeps its
// email. A "@name.surname" at the start goes away too: it looks like the end
// of an email.
func SnippetNames(s string) string {
	const mark = "..." // Multica puts it at each cut
	body, start := strings.CutPrefix(s, mark)
	body, end := strings.CutSuffix(body, mark)
	body = cutDomainRe.ReplaceAllString(body, "$1")
	body = cutEmailRe.ReplaceAllString(MentionNames(body, true), "$1")
	if start {
		body = mark + body
	}
	if end {
		body += mark
	}
	return body
}
