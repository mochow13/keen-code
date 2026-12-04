package syntax

import (
	"image/color"
	"testing"

	"github.com/mochow13/keen-code/internal/linediff"

	repltheme "github.com/mochow13/keen-code/internal/cli/repl/theme"
)

// emphasized returns the runs of text that carry an emphasis background.
func emphasized(line SpanLine) []string {
	var out []string
	inRun := false
	for _, span := range line {
		switch {
		case span.Background == nil:
			inRun = false
		case inRun:
			out[len(out)-1] += span.Text
		default:
			out, inRun = append(out, span.Text), true
		}
	}
	return out
}

func TestEmphasizeChangesSplitsSyntaxSpans(t *testing.T) {
	oldLines := []SourceLine{{Number: 1, Text: "x := compute(a, b)"}, {Number: 2, Text: "return x"}}
	newLines := []SourceLine{{Number: 1, Text: "x := computeAll(a, b)"}, {Number: 2, Text: "return x"}}
	oldHL, newHL := HighlightDiff("main.go", oldLines, newLines)
	lines := []SpanLine{oldHL[0], newHL[0], oldHL[1]}
	kinds := []LineKind{LineRemoved, LineAdded, LineContext}
	EmphasizeChanges(lines, kinds)

	if got := plainText(lines[0]); got != oldLines[0].Text {
		t.Fatalf("removed text = %q", got)
	}
	if got := plainText(lines[1]); got != newLines[0].Text {
		t.Fatalf("added text = %q", got)
	}
	if got := emphasized(lines[0]); len(got) != 1 || got[0] != "compute" {
		t.Fatalf("removed emphasis = %q", got)
	}
	if got := emphasized(lines[1]); len(got) != 1 || got[0] != "computeAll" {
		t.Fatalf("added emphasis = %q", got)
	}
	if lines[1][0].Background != nil || !hasForeground(lines[1]) {
		t.Fatal("unchanged words should keep the line background and syntax colors")
	}
	for _, span := range lines[0] {
		if span.Background != nil && span.Background != repltheme.DiffRemoveEmphasisBgColor {
			t.Fatal("removed words should use the removal emphasis color")
		}
	}
	if emphasized(lines[2]) != nil {
		t.Fatal("context lines must not be emphasized")
	}
}

func TestEmphasizeSplitsAcrossSpanBoundaries(t *testing.T) {
	red := color.RGBA{R: 255, A: 255}
	bg := color.RGBA{B: 255, A: 255}
	line := SpanLine{{Text: "abc", Foreground: red, Bold: true}, {Text: "def"}, {Text: "ghi"}}
	got := emphasize(line, []linediff.Range{{Start: 1, End: 4}, {Start: 6, End: 7}, {Start: 8, End: 9}}, bg)

	want := []struct {
		text string
		bg   bool
	}{{"a", false}, {"bc", true}, {"d", true}, {"ef", false}, {"g", true}, {"h", false}, {"i", true}}
	if len(got) != len(want) {
		t.Fatalf("spans = %+v", got)
	}
	for i, w := range want {
		if got[i].Text != w.text || (got[i].Background == bg) != w.bg {
			t.Fatalf("span %d = %+v, want text %q emphasized=%v", i, got[i], w.text, w.bg)
		}
	}
	if got[1].Foreground != red || !got[1].Bold {
		t.Fatal("split spans should keep their syntax style")
	}
	if line[0].Background != nil {
		t.Fatal("input line must not be modified")
	}
}

func TestEmphasizeChangesPairsEachBlockSeparately(t *testing.T) {
	plain := func(s string) SpanLine { return SpanLine{{Text: s}} }
	lines := []SpanLine{plain("alpha one"), plain("alpha two"), plain("keep"), plain("beta three"), plain("beta four")}
	kinds := []LineKind{LineRemoved, LineAdded, LineContext, LineRemoved, LineAdded}
	EmphasizeChanges(lines, kinds)
	for i, want := range [][]string{{"one"}, {"two"}, nil, {"three"}, {"four"}} {
		if got := emphasized(lines[i]); len(got) != len(want) || (len(want) > 0 && got[0] != want[0]) {
			t.Fatalf("line %d emphasis = %q, want %q", i, got, want)
		}
	}
}

func TestEmphasizeChangesLeavesPureInsertionsAndRewritesPlain(t *testing.T) {
	plain := func(s string) SpanLine { return SpanLine{{Text: s}} }
	lines := []SpanLine{plain("new line"), plain("keep"), plain("import os"), plain("func main() {")}
	kinds := []LineKind{LineAdded, LineContext, LineRemoved, LineAdded}
	EmphasizeChanges(lines, kinds)
	for i, line := range lines {
		if got := emphasized(line); got != nil {
			t.Fatalf("line %d should not be emphasized, got %q", i, got)
		}
	}
}
