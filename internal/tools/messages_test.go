package tools

import (
	"strings"
	"testing"
	"unicode"
)

// A name of Multica with Unicode format characters (bidi overrides, zero
// width spaces, isolates) can change how a confirmation question reads.
func TestCleanRemovesFormatCharacters(t *testing.T) {
	in := "Revisor\u202Eodagerf\u200B\u2066x\u2069\u200E\uFEFF"
	got := clean(in)
	for _, r := range got {
		if unicode.Is(unicode.Cf, r) || unicode.IsControl(r) {
			t.Fatalf("clean(%q) = %q: keeps %U", in, got, r)
		}
	}
	if !strings.HasPrefix(got, "Revisor odagerf") {
		t.Fatalf("clean(%q) = %q", in, got)
	}
}
