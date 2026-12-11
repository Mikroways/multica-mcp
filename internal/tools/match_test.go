package tools

import (
	"errors"
	"testing"
)

func TestMatchName(t *testing.T) {
	cands := []candidate{
		{ID: "11111111-aaaa", Name: "MCP Server Engineer", Kind: "agent"},
		{ID: "22222222-bbbb", Name: "Security Reviewer", Kind: "agent"},
		{ID: "33333333-cccc", Name: "José Pérez", Kind: "member"},
		{ID: "44444444-dddd", Name: "Josefina Paz", Kind: "member"},
		{ID: "55555555-eeee", Name: "Server", Kind: "squad"},
	}
	cases := []struct {
		in      string
		wantID  string
		wantErr error
		nMatch  int
	}{
		{in: "Security Reviewer", wantID: "22222222-bbbb"},
		{in: "security reviewer", wantID: "22222222-bbbb"},
		{in: "@Security Reviewer", wantID: "22222222-bbbb"},
		{in: "reviewer", wantID: "22222222-bbbb"},
		{in: "jose perez", wantID: "33333333-cccc"}, // without accents, from voice
		{in: "Server", wantID: "55555555-eeee"},     // exact match wins over substring
		{in: "22222222-bbbb", wantID: "22222222-bbbb"},
		{in: "jos", wantErr: errAmbiguous, nMatch: 2},
		{in: "nadie", wantErr: errNoMatch},
		{in: "  ", wantErr: errNoMatch},
	}
	for _, c := range cases {
		got, matches, err := matchName(c.in, cands)
		if c.wantErr != nil {
			if !errors.Is(err, c.wantErr) || len(matches) != c.nMatch {
				t.Errorf("%q: got %v with %d matches, want %v with %d", c.in, err, len(matches), c.wantErr, c.nMatch)
			}
			continue
		}
		if err != nil || got.ID != c.wantID {
			t.Errorf("%q: got %+v, %v; want %s", c.in, got, err, c.wantID)
		}
	}
}

func TestIssueRef(t *testing.T) {
	cases := map[string]string{
		"LABSMW-182":                           "LABSMW-182",
		"labsmw 182":                           "LABSMW-182",
		"182":                                  "LABSMW-182",
		"#182":                                 "LABSMW-182",
		" labsmw-182":                          "LABSMW-182",
		"01a25b8a-3753-7991-bb96-6af217609827": "01a25b8a-3753-7991-bb96-6af217609827",
	}
	for in, want := range cases {
		got, ok := issueRef(in, "LABSMW")
		if !ok || got != want {
			t.Errorf("issueRef(%q) = %q, %v; want %q", in, got, ok, want)
		}
	}
	for _, bad := range []string{"", "../x", "LABSMW-", "a/b", "123?x=1"} {
		if got, ok := issueRef(bad, "LABSMW"); ok {
			t.Errorf("issueRef(%q) = %q, want rejected", bad, got)
		}
	}
}
