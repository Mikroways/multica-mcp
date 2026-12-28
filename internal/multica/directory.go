package multica

import (
	"context"
	"encoding/json"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"strings"
)

// Members and projects, as in Multica v0.14.3 (also v0.16.1). The structs are
// allow-lists: Multica also sends the email and the avatar of a member.

// PersonName is the name of a person. A person can write an email as the
// name: the decoder keeps only the part before the "@". Every struct with the
// name of a person uses this type, so no tool can show the email.
type PersonName string

// emailRe finds an email in a name. The domain needs no dot (ana@localhost).
var emailRe = regexp.MustCompile(`([^\s@＠﹫<>(),;:]+)[@＠﹫][^\s<>(),;:]+`)

// stripEmails keeps only the part before the "@" of each email of a name.
func stripEmails(name string) string { return emailRe.ReplaceAllString(name, "$1") }

// UnmarshalJSON reads a string without emails. null is "".
func (n *PersonName) UnmarshalJSON(b []byte) error {
	var s string
	if err := json.Unmarshal(b, &s); err != nil {
		return err
	}
	*n = PersonName(stripEmails(s))
	return nil
}

// Member is a member of a workspace. UserID is the assignee ID of a member.
// Role is owner, admin, member or guest. CreatedAt is the date when the
// person joined the workspace.
type Member struct {
	UserID    string     `json:"user_id"`
	Name      PersonName `json:"name"`
	Role      string     `json:"role"`
	CreatedAt Time       `json:"created_at"`
}

// guestsCapability tells Multica that the client knows the role guest.
// Without it, Multica leaves the guests out of the list, and says nothing
// (workspace.go:660, :688). It gives no other permission: a guest still sees
// only the guests of the same projects.
const guestsCapability = "workspace-guests-v1"

// Members returns the members of a workspace, the oldest first.
func (c *Client) Members(ctx context.Context, bearer, workspace string) ([]Member, error) {
	var out []Member
	cl := c.ws(http.MethodGet, "/api/workspaces/{id}/members", "/api/workspaces/"+esc(workspace)+"/members", bearer, workspace)
	cl.capabilities = guestsCapability
	err := c.send(ctx, cl, nil, &out)
	return out, err
}

// ProjectList is one page of projects. Total counts all the projects that
// the user can see.
type ProjectList struct {
	Projects []Project `json:"projects"`
	Total    int       `json:"total"`
}

// ProjectPage returns one page of the projects that are not archived, the
// most recent first. limit is 1 to 200 (project_list.go:17). Projects of the
// same second go by title and ID, so the order is stable between pages
// (project_list.go, sortProjectResponses).
func (c *Client) ProjectPage(ctx context.Context, bearer, workspace string, limit, offset int) (ProjectList, error) {
	q := url.Values{"limit": {strconv.Itoa(limit)}, "offset": {strconv.Itoa(offset)}}
	var out ProjectList
	const route = "/api/projects"
	err := c.send(ctx, c.ws(http.MethodGet, route, route+"?"+q.Encode(), bearer, workspace), nil, &out)
	return out, err
}

// ProjectStatusCounts counts the issues of each project by status key, in one
// read: the compound group "project" and "status" of the issue table
// (issue_table_group.go:281-352). It takes at most 100 projects. The statuses
// are in the order of Multica, only the ones with issues. A project without
// issues is not in the map.
//
// The list of projects also has counts (progress), but by category and not by
// status, and Multica sends zeros when it cannot read them (project.go:196).
func (c *Client) ProjectStatusCounts(ctx context.Context, bearer, workspace string, projectIDs []string) (map[string][]FacetCount, error) {
	counts := make(map[string][]FacetCount, len(projectIDs))
	if len(projectIDs) == 0 {
		return counts, nil // no filter would count the whole workspace
	}
	spec := TableQuery{}.spec()
	spec.Filters.ProjectIDs = projectIDs
	in := map[string]any{
		"query": spec,
		"group": map[string]string{"kind": "compound", "primary": "project", "secondary": "status"},
		"page":  map[string]int{"limit": len(projectIDs)},
	}
	type group struct {
		Value struct {
			ProjectID string `json:"project_id"`
			Status    string `json:"status"`
		} `json:"value"`
		Count int `json:"count"`
	}
	var out struct {
		Groups []struct {
			group
			Secondary []group `json:"secondary_groups"`
		} `json:"groups"`
	}
	const route = "/api/issues/table/groups"
	cl := c.ws(http.MethodPost, route, route, bearer, workspace)
	cl.read = true
	if err := c.send(ctx, cl, in, &out); err != nil {
		return nil, err
	}
	for _, g := range out.Groups {
		for _, s := range g.Secondary {
			if s.Count > 0 {
				counts[g.Value.ProjectID] = append(counts[g.Value.ProjectID], FacetCount{Key: s.Value.Status, Count: s.Count})
			}
		}
	}
	return counts, nil
}

// Mentions of a person in a description or a comment. The editor of Multica
// writes a link, with the brackets of the name escaped
// (packages/views/editor/schema/mention.ts). Old records have a shortcode
// (packages/ui/markdown/mentions.ts).
const mentionLabel = `(?:\\.|\[[^\[\]]*\]|[^\[\]\\])+`

var (
	mentionLinkRe  = regexp.MustCompile(`(?s)\[(` + mentionLabel + `)\]\(mention://member/`)
	mentionOldRe   = regexp.MustCompile(`\[@\s+[^\]]*\]`)
	mentionOldID   = regexp.MustCompile(`\bid="[^"]+"`)
	mentionOldName = regexp.MustCompile(`\blabel="[^"]*"`)
	// mentionCutRe is a mention without its end at the end of a cut text. The
	// cut can leave the "\" of an escape alone.
	mentionCutRe = regexp.MustCompile(`(?s)\[@` + mentionLabel + `(?:\](?:\([^)\s]*)?|\\)?$`)

	labelEscape   = strings.NewReplacer(`\`, `\\`, `[`, `\[`, `]`, `\]`, `(`, `\(`, `)`, `\)`)
	labelUnescape = strings.NewReplacer(`\\`, `\`, `\[`, `[`, `\]`, `]`, `\(`, `(`, `\)`, `)`)
)

// MentionNames applies the rule of PersonName to the names in the mentions of
// people of s. Multica copies the name of the person into the text: the
// author did not write it. The rest of the text does not change. Use it
// before a cut: a cut mention is not a mention.
//
// cut tells that Multica already cut s (Comment.Truncated): an open mention
// at the end also follows the rule.
func MentionNames(s string, cut bool) string {
	s = mentionLinkRe.ReplaceAllStringFunc(s, func(m string) string {
		label := mentionLinkRe.FindStringSubmatch(m)[1]
		name := labelUnescape.Replace(label)
		clean := stripEmails(name)
		if clean == name {
			return m
		}
		return "[" + labelEscape.Replace(clean) + "](mention://member/"
	})
	s = mentionOldRe.ReplaceAllStringFunc(s, func(m string) string {
		if !mentionOldID.MatchString(m) {
			return m // Multica does not read it as a mention
		}
		return mentionOldName.ReplaceAllStringFunc(m, func(attr string) string {
			name := strings.TrimSuffix(strings.TrimPrefix(attr, `label="`), `"`)
			return `label="` + stripEmails(name) + `"`
		})
	})
	if !cut {
		return s
	}
	const mark = "…" // Multica ends a cut text with it (comment.go:186-196)
	body, marked := strings.CutSuffix(s, mark)
	body = mentionCutRe.ReplaceAllStringFunc(body, func(m string) string {
		// Only the name: the "[@", the "]" and the start of the link stay.
		name, link, closed := strings.Cut(strings.TrimPrefix(m, "[@"), "](")
		if closed {
			link = "](" + link
		} else if name, closed = strings.CutSuffix(name, "]"); closed {
			link = "]"
		}
		return "[@" + stripEmails(name) + link
	})
	if marked {
		body += mark
	}
	return body
}
