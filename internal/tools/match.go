package tools

import (
	"errors"
	"regexp"
	"strings"
	"sync"
	"unicode"

	"golang.org/x/text/runes"
	"golang.org/x/text/transform"
	"golang.org/x/text/unicode/norm"
)

// candidate is a person, agent, squad or project that a name can resolve to.
type candidate struct {
	ID   string
	Name string
	Kind string // "member", "agent", "squad" or "project"
	Type string // the kind in words, for a question; "" for a project or a workspace
}

var (
	errNoMatch   = errors.New("tools: no match")
	errAmbiguous = errors.New("tools: more than one match")
)

// noAccents keeps the transformers of fold. A new one takes 9 KB, and
// matchName folds each name of a workspace.
var noAccents = sync.Pool{New: func() any {
	return transform.Chain(norm.NFD, runes.Remove(runes.In(unicode.Mn)), norm.NFC)
}}

// fold returns s in lower case, without accents and with single spaces.
// The voice transcription often loses accents.
func fold(s string) string {
	t := noAccents.Get().(transform.Transformer)
	defer noAccents.Put(t)
	out, _, err := transform.String(t, s)
	if err != nil {
		out = s
	}
	return strings.Join(strings.Fields(strings.ToLower(out)), " ")
}

// matchName resolves in to one candidate, like the Multica CLI
// (server/cmd/multica/cmd_issue.go, matchAssignee): first the ID (full or
// the first 8 characters), then the exact name, then a part of the name.
// The first group with matches decides. More than one match in that group
// returns errAmbiguous and the matches.
func matchName(in string, cands []candidate) (candidate, []candidate, error) {
	in = strings.TrimSpace(strings.TrimLeft(strings.TrimSpace(in), "@＠"))
	if in == "" {
		return candidate{}, nil, errNoMatch
	}
	want := fold(in)
	var byID, exact, part []candidate
	for _, c := range cands {
		name := fold(c.Name)
		switch {
		case strings.EqualFold(c.ID, in) || (len(c.ID) >= 8 && strings.EqualFold(c.ID[:8], in)):
			byID = append(byID, c)
		case name == want:
			exact = append(exact, c)
		case strings.Contains(name, want):
			part = append(part, c)
		}
	}
	for _, group := range [][]candidate{byID, exact, part} {
		switch len(group) {
		case 0:
			continue
		case 1:
			return group[0], nil, nil
		default:
			return candidate{}, group, errAmbiguous
		}
	}
	return candidate{}, nil, errNoMatch
}

var (
	uuidRe   = regexp.MustCompile(`^[0-9a-fA-F]{8}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{12}$`)
	numberRe = regexp.MustCompile(`^#?\s*([0-9]{1,9})$`)
	identRe  = regexp.MustCompile(`^([A-Za-z][A-Za-z0-9]{0,19})[\s-]+([0-9]{1,9})$`)
)

// issueRef returns the value for the {id} of /api/issues/{id}: a UUID or an
// identifier such as ACME-182. A number alone uses prefix (the issue prefix
// of the workspace). It rejects any other text: the value goes in a URL path.
func issueRef(in, prefix string) (string, bool) {
	in = strings.TrimSpace(in)
	if uuidRe.MatchString(in) {
		return strings.ToLower(in), true
	}
	if m := numberRe.FindStringSubmatch(in); m != nil && prefix != "" {
		return strings.ToUpper(prefix) + "-" + m[1], true
	}
	if m := identRe.FindStringSubmatch(in); m != nil {
		return strings.ToUpper(m[1]) + "-" + m[2], true
	}
	return "", false
}
