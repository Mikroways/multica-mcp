package tools

import (
	"strings"
	"testing"
	"unicode"
)

// oldCut is the rule of cut before it stopped at the limit: clean the whole
// text, then cut it.
func oldCut(s string, n int) (string, bool) {
	s = strings.Map(func(r rune) rune {
		if unicode.IsControl(r) || unicode.Is(unicode.Cf, r) || r == '\u2028' || r == '\u2029' {
			return ' '
		}
		if unicode.In(r, unicode.Variation_Selector, unicode.Other_Default_Ignorable_Code_Point) {
			return -1
		}
		return r
	}, s)
	s = strings.Join(strings.Fields(s), " ")
	if r := []rune(s); n > 0 && len(r) > n {
		return string(r[:n-1]) + "…", true
	}
	return s, false
}

// The text is the same as when the server cleaned all of it before the cut.
func TestCutGivesTheSameText(t *testing.T) {
	pieces := []string{"", " ", "a", "ñandú", "\n\t", "\u200b", "\ufe0f", "\u3164", "\u2028", "\x00", "\xff", "palabra larga", "👩\u200d💻", "\u00a0", "…"}
	for _, a := range pieces {
		for _, b := range pieces {
			for _, c := range pieces {
				s := a + b + c + a
				for n := 0; n <= 12; n++ {
					want, wantCut := oldCut(s, n)
					if got, gotCut := cut(s, n); got != want || gotCut != wantCut {
						t.Fatalf("cut(%q, %d) = %q, %v; want %q, %v", s, n, got, gotCut, want, wantCut)
					}
					if got := cleanN(s, n); got != want {
						t.Fatalf("cleanN(%q, %d) = %q, want %q", s, n, got, want)
					}
				}
			}
		}
	}
}

// bytesPerRun is the memory that one run of f takes.
func bytesPerRun(f func()) int64 {
	return testing.Benchmark(func(b *testing.B) {
		b.ReportAllocs()
		for range b.N {
			f()
		}
	}).AllocedBytesPerOp()
}

// A long text takes the memory of the part that stays, not of all the text:
// many ver_issue at a time used all the memory of the container.
func TestCutOfALongTextUsesLittleMemory(t *testing.T) {
	long := strings.Repeat("ab ", 1<<20/3)
	if n := bytesPerRun(func() { cut(long, maxDescription) }); n > 64<<10 {
		t.Errorf("%d bytes to keep %d characters", n, maxDescription)
	}
}

// matchName folds each name of a workspace: 5000 names took 47 MB.
func TestFoldUsesLittleMemory(t *testing.T) {
	// About 1 KB; 3 KB with -race, where a sync.Pool drops some of its items.
	if n := bytesPerRun(func() { fold("Pérsona 123") }); n > 5<<10 {
		t.Errorf("%d bytes for one name", n)
	}
}
