package tools

import (
	"encoding/json"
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

// LABSMW-241: a variation selector has no shape of its own. A run of them can
// carry text that a person does not see. They go away and leave no space.
func TestCleanRemovesVariationSelectors(t *testing.T) {
	in := "Cora\uFE00zón \u2764\uFE0F"
	for r := rune(0xE0100); r <= 0xE01EF; r++ {
		in += string(r)
	}
	const want = "Corazón \u2764"
	for name, got := range map[string]string{"clean": clean(in), "oneLine": oneLine(in), "cleanN": cleanN(in, 9)} {
		if got != want {
			t.Errorf("%s: %+q, want %+q", name, got, want)
		}
	}
}

// The other characters that no program has to show (Hangul fillers, reserved
// code points) can also carry text that a person does not see.
func TestCleanRemovesInvisibleCharacters(t *testing.T) {
	n := 0
	for _, r16 := range unicode.Other_Default_Ignorable_Code_Point.R16 {
		for r := rune(r16.Lo); r <= rune(r16.Hi); r += rune(r16.Stride) {
			n++
			if got := oneLine("a" + string(r) + "b"); got != "ab" {
				t.Errorf("%U: %+q", r, got)
			}
		}
	}
	bad := 0
	for _, r32 := range unicode.Other_Default_Ignorable_Code_Point.R32 {
		for r := rune(r32.Lo); r <= rune(r32.Hi); r += rune(r32.Stride) {
			n++
			if oneLine("a"+string(r)+"b") != "ab" {
				bad++
			}
		}
	}
	if bad > 0 || n < 3600 {
		t.Errorf("%d of %d characters stay", bad, n)
	}
}

// LABSMW-195: "aviso" is the first key of every structured output with text of
// Multica, so a client that shows the JSON shows the fixed line first.
func TestAvisoIsTheFirstKey(t *testing.T) {
	for _, v := range []any{WorkspaceList{}, IssueListOutput{}, IssueOutput{}, StatusOutput{}, WriteOutput{}, SearchOutput{}} {
		b, err := json.Marshal(v)
		if err != nil {
			t.Fatal(err)
		}
		if !strings.HasPrefix(string(b), `{"aviso":`) {
			t.Errorf("%T: %s", v, b)
		}
	}
}

// oneLine does not cut: the client sends a name or a slug back to a tool.
func TestOneLineDoesNotCut(t *testing.T) {
	in := strings.Repeat("a", 200) + "‮\nb"
	if got := oneLine(in); got != strings.Repeat("a", 200)+" b" {
		t.Fatalf("oneLine(%q) = %q", in, got)
	}
}
