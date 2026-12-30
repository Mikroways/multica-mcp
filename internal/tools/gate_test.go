package tools

import (
	"fmt"
	"strings"
	"testing"
	"unicode/utf8"
)

// agentsLine returns the names of the "- Agentes (N): " line of the preview data.
func agentsLine(t *testing.T, pv preview) string {
	t.Helper()
	for _, line := range strings.Split(pv.data(), "\n") {
		if names, ok := strings.CutPrefix(line, fmt.Sprintf("- Agentes (%d): ", len(pv.Agents))); ok {
			return names
		}
	}
	t.Fatalf("no Agentes line in %q", pv.data())
	return ""
}

func agents(n int, name func(i int) string) []agentRef {
	out := make([]agentRef, n)
	for i := range out {
		out[i] = agentRef{ID: fmt.Sprintf("agent-%d", i), Name: name(i)}
	}
	return out
}

// A short list of agents shows every name.
func TestAgentsLineShowsAllNamesWhenShort(t *testing.T) {
	pv := preview{Agents: agents(3, func(i int) string { return fmt.Sprintf("Agente %d", i) })}
	if got, want := agentsLine(t, pv), "Agente 0, Agente 1, Agente 2"; got != want {
		t.Fatalf("Agentes line %q, want %q", got, want)
	}
}

// LABSMW-201, criterion 2: the Agentes line has a maximum total length. When
// the names do not fit, the line ends with the number of agents not shown.
func TestAgentsLineHasAMaximumLength(t *testing.T) {
	long := func(i int) string { return fmt.Sprintf("%02d", i) + strings.Repeat("x", 100) }
	for _, n := range []int{3, 10, 150} {
		t.Run(fmt.Sprint(n), func(t *testing.T) {
			pv := preview{Agents: agents(n, long)}
			got := agentsLine(t, pv)
			if l := utf8.RuneCountInString(got); l > maxAgentsLine {
				t.Fatalf("Agentes line has %d characters, max %d", l, maxAgentsLine)
			}
			if !strings.HasPrefix(got, clean(long(0))) {
				t.Fatalf("Agentes line %q does not start with the first name", got)
			}
			shown := strings.Count(got, ", ") + 1
			if shown >= n {
				t.Fatalf("Agentes line %q shows %d of %d long names", got, shown, n)
			}
			if want := fmt.Sprintf(" y %d más", n-shown); !strings.HasSuffix(got, want) {
				t.Fatalf("Agentes line %q does not end with %q", got, want)
			}
		})
	}
}
