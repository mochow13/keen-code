package linediff

import (
	"fmt"
	"math/rand"
	"strings"
	"testing"
	"unicode/utf8"
)

func countChanges(hunks []Hunk) (del, ins int) {
	for _, h := range hunks {
		for _, l := range h.Lines {
			switch l.Kind {
			case Delete:
				del++
			case Insert:
				ins++
			}
		}
	}
	return del, ins
}

func changedText(hunks []Hunk) []string {
	var out []string
	for _, h := range hunks {
		for _, l := range h.Lines {
			switch l.Kind {
			case Delete:
				out = append(out, "-"+l.Text)
			case Insert:
				out = append(out, "+"+l.Text)
			}
		}
	}
	return out
}

// apply rebuilds both sides from the hunks plus the untouched lines of old.
func apply(t *testing.T, old string, hunks []Hunk) (string, string) {
	t.Helper()
	oldLines := splitLines(old)
	var gotOld, gotNew strings.Builder
	next := 0
	for _, h := range hunks {
		for ; next < h.OldStart-1; next++ {
			gotOld.WriteString(oldLines[next])
			gotNew.WriteString(oldLines[next])
		}
		oldCount, newCount := 0, 0
		for _, l := range h.Lines {
			switch l.Kind {
			case Equal:
				if l.Old != next+1 {
					t.Fatalf("context old line %d, want %d", l.Old, next+1)
				}
				gotOld.WriteString(oldLines[next])
				gotNew.WriteString(oldLines[next])
				next++
				oldCount++
				newCount++
			case Delete:
				if l.Old != next+1 || l.New != 0 {
					t.Fatalf("deleted line numbers %+v, want old %d", l, next+1)
				}
				gotOld.WriteString(oldLines[next])
				next++
				oldCount++
			case Insert:
				if l.Old != 0 || l.New != h.NewStart+newCount {
					t.Fatalf("inserted line numbers %+v, want new %d", l, h.NewStart+newCount)
				}
				gotNew.WriteString(l.Text + "\n")
				newCount++
			}
		}
		if oldCount != h.OldCount || newCount != h.NewCount {
			t.Fatalf("hunk counts %d/%d, want %d/%d", h.OldCount, h.NewCount, oldCount, newCount)
		}
	}
	for ; next < len(oldLines); next++ {
		gotOld.WriteString(oldLines[next])
		gotNew.WriteString(oldLines[next])
	}
	return gotOld.String(), gotNew.String()
}

func lcsLen(a, b []string) int {
	dp := make([][]int, len(a)+1)
	for i := range dp {
		dp[i] = make([]int, len(b)+1)
	}
	for i := len(a) - 1; i >= 0; i-- {
		for j := len(b) - 1; j >= 0; j-- {
			if a[i] == b[j] {
				dp[i][j] = dp[i+1][j+1] + 1
			} else {
				dp[i][j] = max(dp[i+1][j], dp[i][j+1])
			}
		}
	}
	return dp[0][0]
}

func TestComputeScatteredEditsStayMinimal(t *testing.T) {
	var a, b strings.Builder
	want := 0
	for i := range 2000 {
		fmt.Fprintf(&a, "line %d\n", i)
		if i%30 == 0 {
			fmt.Fprintf(&b, "line %d changed\n", i)
			want++
		} else {
			fmt.Fprintf(&b, "line %d\n", i)
		}
	}
	hunks := Compute(a.String(), b.String(), 3)
	del, ins := countChanges(hunks)
	if del != want || ins != want || len(hunks) != want {
		t.Fatalf("got %d hunks, -%d +%d; want %d hunks, -%d +%d", len(hunks), del, ins, want, want, want)
	}
}

func TestComputeRandomEditsAreMinimalAndApply(t *testing.T) {
	rng := rand.New(rand.NewSource(1))
	vocab := []string{"a\n", "b\n", "c\n", "\n", "}\n", "\tx\n", "\ty\n"}
	gen := func(n int) []string {
		out := make([]string, n)
		for i := range out {
			out[i] = vocab[rng.Intn(len(vocab))]
		}
		return out
	}
	for iter := range 2000 {
		a := gen(rng.Intn(40))
		b := append([]string(nil), a...)
		for range rng.Intn(8) {
			switch p := rng.Intn(len(b) + 1); rng.Intn(3) {
			case 0:
				b = append(b[:p], append(gen(1+rng.Intn(3)), b[p:]...)...)
			case 1:
				if p < len(b) {
					b = append(b[:p], b[p+1:]...)
				}
			default:
				if p < len(b) {
					b[p] = vocab[rng.Intn(len(vocab))]
				}
			}
		}
		old, new := strings.Join(a, ""), strings.Join(b, "")
		hunks := Compute(old, new, rng.Intn(4))
		gotOld, gotNew := apply(t, old, hunks)
		if gotOld != old || gotNew != new {
			t.Fatalf("iter %d: hunks do not reproduce inputs\nold=%q\nnew=%q\nhunks=%+v", iter, old, new, hunks)
		}
		del, ins := countChanges(hunks)
		if l := lcsLen(a, b); del != len(a)-l || ins != len(b)-l {
			t.Fatalf("iter %d: -%d +%d, minimal is -%d +%d", iter, del, ins, len(a)-l, len(b)-l)
		}
	}
}

func TestComputeHeuristicSplitStaysCorrect(t *testing.T) {
	rng := rand.New(rand.NewSource(2))
	var a, b strings.Builder
	for i := range 6000 {
		fmt.Fprintf(&a, "%d\n", rng.Intn(50))
		if i%1000 == 0 {
			fmt.Fprintf(&b, "same %d\n", i)
		} else {
			fmt.Fprintf(&b, "%d\n", rng.Intn(50))
		}
	}
	hunks := Compute(a.String(), b.String(), 3)
	gotOld, gotNew := apply(t, a.String(), hunks)
	if gotOld != a.String() || gotNew != b.String() {
		t.Fatal("hunks do not reproduce inputs")
	}
}

func TestComputeInsertedFunctionKeepsBracesTogether(t *testing.T) {
	old := "func a() {\n\treturn\n}\n\nfunc c() {\n\treturn\n}\n"
	new := "func a() {\n\treturn\n}\n\nfunc b() {\n\treturn\n}\n\nfunc c() {\n\treturn\n}\n"
	got := changedText(Compute(old, new, 3))
	want := []string{"+", "+func b() {", "+\treturn", "+}"}
	if strings.Join(got, "|") != strings.Join(want, "|") {
		t.Fatalf("changed = %q, want %q", got, want)
	}
}

func TestComputeMissingTrailingNewline(t *testing.T) {
	hunks := Compute("a\nb", "a\nb\n", 3)
	if got := changedText(hunks); strings.Join(got, "|") != "-b|+b" {
		t.Fatalf("changed = %q", got)
	}
}

func TestComputeEmptySides(t *testing.T) {
	hunks := Compute("", "x\ny\n", 3)
	if len(hunks) != 1 || hunks[0].OldStart != 1 || hunks[0].NewStart != 1 || hunks[0].NewCount != 2 {
		t.Fatalf("hunks = %+v", hunks)
	}
	hunks = Compute("x\ny\n", "", 3)
	if len(hunks) != 1 || hunks[0].OldCount != 2 || hunks[0].NewCount != 0 {
		t.Fatalf("hunks = %+v", hunks)
	}
	if hunks := Compute("same\n", "same\n", 3); hunks != nil {
		t.Fatalf("hunks = %+v", hunks)
	}
}

// rangeTexts returns the text of each range; compare with %q so separate
// ranges are distinguishable from one range containing a space.
func rangeTexts(lines []string, ranges [][]Range) [][]string {
	out := make([][]string, len(lines))
	for i, rs := range ranges {
		for _, r := range rs {
			out[i] = append(out[i], lines[i][r.Start:r.End])
		}
	}
	return out
}

func TestInlineMarksChangedWords(t *testing.T) {
	oldLines := []string{"\treturn fmt.Errorf(\"load %s: %w\", name, err)", "}"}
	newLines := []string{"\treturn fmt.Errorf(\"read config %s: %w\", path, err)", "}"}
	oldRanges, newRanges := Inline(oldLines, newLines)
	if got, want := fmt.Sprintf("%q", rangeTexts(oldLines, oldRanges)), `[["load" "name"] []]`; got != want {
		t.Fatalf("old ranges %s, want %s", got, want)
	}
	if got, want := fmt.Sprintf("%q", rangeTexts(newLines, newRanges)), `[["read config" "path"] []]`; got != want {
		t.Fatalf("new ranges %s, want %s", got, want)
	}
}

func TestInlineAcrossUnevenBlocks(t *testing.T) {
	oldLines := []string{"x := compute(a, b)"}
	newLines := []string{"x := compute(", "\ta, b, c,", ")"}
	oldRanges, newRanges := Inline(oldLines, newLines)
	if got, want := fmt.Sprintf("%q", rangeTexts(oldLines, oldRanges)), `[[]]`; got != want {
		t.Fatalf("old ranges %s, want %s", got, want)
	}
	if got, want := fmt.Sprintf("%q", rangeTexts(newLines, newRanges)), `[[] ["\t" ", c,"] []]`; got != want {
		t.Fatalf("new ranges %q, want %q", got, want)
	}
}

func TestInlineSkipsUnrelatedBlocks(t *testing.T) {
	oldRanges, newRanges := Inline([]string{"import os"}, []string{"func main() {"})
	if oldRanges != nil || newRanges != nil {
		t.Fatalf("expected no inline ranges, got %v %v", oldRanges, newRanges)
	}
	if o, n := Inline(nil, []string{"x"}); o != nil || n != nil {
		t.Fatalf("pure insertion should have no inline ranges")
	}
}

func TestInlineRangesStayInBounds(t *testing.T) {
	rng := rand.New(rand.NewSource(4))
	words := []string{"a", "bb", " ", "\t", "(", ")", "é", "x_1", ","}
	gen := func() []string {
		lines := make([]string, 1+rng.Intn(3))
		for i := range lines {
			var b strings.Builder
			for range rng.Intn(8) {
				b.WriteString(words[rng.Intn(len(words))])
			}
			lines[i] = b.String()
		}
		return lines
	}
	for range 5000 {
		a, b := gen(), gen()
		oldRanges, newRanges := Inline(a, b)
		for _, side := range []struct {
			lines  []string
			ranges [][]Range
		}{{a, oldRanges}, {b, newRanges}} {
			if side.ranges == nil {
				continue
			}
			if len(side.ranges) != len(side.lines) {
				t.Fatalf("got %d range lists for %d lines", len(side.ranges), len(side.lines))
			}
			for i, rs := range side.ranges {
				prev := -1
				for _, r := range rs {
					if r.Start <= prev || r.Start >= r.End || r.End > len(side.lines[i]) {
						t.Fatalf("bad range %+v in %q (lines %q vs %q)", r, side.lines[i], a, b)
					}
					if !utf8.ValidString(side.lines[i][r.Start:r.End]) {
						t.Fatalf("range %+v splits a character in %q", r, side.lines[i])
					}
					prev = r.End
				}
			}
		}
	}
}

func numbered(n int, changed map[int]bool) string {
	var b strings.Builder
	for i := 1; i <= n; i++ {
		if changed[i] {
			fmt.Fprintf(&b, "changed %d\n", i)
		} else {
			fmt.Fprintf(&b, "line %d\n", i)
		}
	}
	return b.String()
}

func TestComputeHunkMergingAndHeaders(t *testing.T) {
	old := numbered(30, nil)
	for _, tc := range []struct {
		name    string
		changed map[int]bool
		want    []Hunk
	}{
		{"gap of six context lines merges", map[int]bool{10: true, 17: true}, []Hunk{{OldStart: 7, OldCount: 14, NewStart: 7, NewCount: 14}}},
		{"gap of seven context lines splits", map[int]bool{10: true, 18: true}, []Hunk{
			{OldStart: 7, OldCount: 7, NewStart: 7, NewCount: 7},
			{OldStart: 15, OldCount: 7, NewStart: 15, NewCount: 7},
		}},
		{"context is clipped at file edges", map[int]bool{1: true, 30: true}, []Hunk{
			{OldStart: 1, OldCount: 4, NewStart: 1, NewCount: 4},
			{OldStart: 27, OldCount: 4, NewStart: 27, NewCount: 4},
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			hunks := Compute(old, numbered(30, tc.changed), 3)
			if len(hunks) != len(tc.want) {
				t.Fatalf("got %d hunks, want %d: %+v", len(hunks), len(tc.want), hunks)
			}
			for i, h := range hunks {
				w := tc.want[i]
				if h.OldStart != w.OldStart || h.OldCount != w.OldCount || h.NewStart != w.NewStart || h.NewCount != w.NewCount {
					t.Errorf("hunk %d = -%d,%d +%d,%d, want -%d,%d +%d,%d", i, h.OldStart, h.OldCount, h.NewStart, h.NewCount, w.OldStart, w.OldCount, w.NewStart, w.NewCount)
				}
			}
		})
	}
}

func TestComputeZeroContext(t *testing.T) {
	hunks := Compute(numbered(10, nil), numbered(10, map[int]bool{3: true, 5: true}), 0)
	if len(hunks) != 2 || len(hunks[0].Lines) != 2 || hunks[0].OldStart != 3 || hunks[1].OldStart != 5 {
		t.Fatalf("hunks = %+v", hunks)
	}
}

func TestComputeDeletedFunctionKeepsBracesTogether(t *testing.T) {
	old := "func a() {\n\treturn\n}\n\nfunc b() {\n\treturn\n}\n\nfunc c() {\n\treturn\n}\n"
	new := "func a() {\n\treturn\n}\n\nfunc c() {\n\treturn\n}\n"
	got := changedText(Compute(old, new, 3))
	want := []string{"-", "-func b() {", "-\treturn", "-}"}
	if strings.Join(got, "|") != strings.Join(want, "|") {
		t.Fatalf("changed = %q, want %q", got, want)
	}
}

func TestComputeShiftPrefersLessIndentedBoundary(t *testing.T) {
	old := "if x {\n\tif y {\n\t\tdo()\n\t}\n}\n"
	new := "if x {\n\tif y {\n\t\tdo()\n\t}\n\tif y {\n\t\tdo()\n\t}\n}\n"
	got := changedText(Compute(old, new, 3))
	want := []string{"+\tif y {", "+\t\tdo()", "+\t}"}
	if strings.Join(got, "|") != strings.Join(want, "|") {
		t.Fatalf("changed = %q, want %q", got, want)
	}
}

func TestComputeShiftUsesOldSideBoundary(t *testing.T) {
	old := "\tx\nfunc f() {\n\tx\n\n"
	new := "\tx\nfunc f() {\n\tx\n\n\t}\n}\n\n"
	hunks := Compute(old, new, 0)
	want := []string{"+\t}", "+}", "+"}
	if got := changedText(hunks); len(hunks) != 1 || hunks[0].NewStart != 5 || strings.Join(got, "|") != strings.Join(want, "|") {
		t.Fatalf("hunks = %+v, want insertion of %q at new line 5", hunks, want)
	}
}

func TestInlineJoinsWordsSeparatedOnlyBySpaces(t *testing.T) {
	oldLines, newLines := []string{"foo bar baz"}, []string{"one two baz"}
	oldRanges, newRanges := Inline(oldLines, newLines)
	if got := fmt.Sprintf("%q %q", rangeTexts(oldLines, oldRanges), rangeTexts(newLines, newRanges)); got != `[["foo bar"]] [["one two"]]` {
		t.Fatalf("ranges = %s", got)
	}
	oldLines, newLines = []string{"call(a, b)"}, []string{"call(x, y)"}
	oldRanges, _ = Inline(oldLines, newLines)
	if got := fmt.Sprintf("%q", rangeTexts(oldLines, oldRanges)); got != `[["a" "b"]]` {
		t.Fatalf("ranges separated by punctuation should stay apart, got %s", got)
	}
}

func TestInlineSkipsOversizedBlocks(t *testing.T) {
	big := strings.Repeat("word ", 1000)
	if o, n := Inline([]string{big}, []string{big + "x"}); o != nil || n != nil {
		t.Fatal("blocks over 8 KB should not get inline ranges")
	}
	under := strings.Repeat("word ", 700)
	if o, _ := Inline([]string{under}, []string{under + "x"}); o == nil {
		t.Fatal("similar blocks under 8 KB should get inline ranges")
	}
}

func TestInlineIdenticalTextHasNoRanges(t *testing.T) {
	oldRanges, newRanges := Inline([]string{"same line"}, []string{"same line"})
	if len(oldRanges) != 1 || len(newRanges) != 1 || oldRanges[0] != nil || newRanges[0] != nil {
		t.Fatalf("identical text should have empty ranges, got %v %v", oldRanges, newRanges)
	}
}

func TestInlineTokenizesWordsAndUnicode(t *testing.T) {
	got := tokenize("fooBar_2(x, \t héllo)")
	want := []string{"fooBar_2", "(", "x", ",", " \t ", "héllo", ")"}
	if strings.Join(got, "|") != strings.Join(want, "|") {
		t.Fatalf("tokens = %q, want %q", got, want)
	}
	oldLines, newLines := []string{"msg := \"héllo wörld\""}, []string{"msg := \"héllo wörlds\""}
	oldRanges, newRanges := Inline(oldLines, newLines)
	if got := fmt.Sprintf("%q %q", rangeTexts(oldLines, oldRanges), rangeTexts(newLines, newRanges)); got != `[["wörld"]] [["wörlds"]]` {
		t.Fatalf("ranges = %s", got)
	}
}
