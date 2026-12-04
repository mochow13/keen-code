package syntax

import (
	"image/color"
	"strings"

	repltheme "github.com/mochow13/keen-code/internal/cli/repl/theme"
	"github.com/mochow13/keen-code/internal/linediff"
)

type LineKind uint8

const (
	LineContext LineKind = iota
	LineRemoved
	LineAdded
)

// EmphasizeChanges gives the changed words in each block of removed and
// added lines a stronger background, like the inline highlights in editor
// diff views. lines and kinds are parallel; lines is updated in place.
func EmphasizeChanges(lines []SpanLine, kinds []LineKind) {
	for start := 0; start < len(lines); {
		if kinds[start] == LineContext {
			start++
			continue
		}
		end := start
		var removed, added []int
		for ; end < len(lines) && kinds[end] != LineContext; end++ {
			if kinds[end] == LineRemoved {
				removed = append(removed, end)
			} else {
				added = append(added, end)
			}
		}
		oldRanges, newRanges := linediff.Inline(texts(lines, removed), texts(lines, added))
		for i, r := range oldRanges {
			lines[removed[i]] = emphasize(lines[removed[i]], r, repltheme.DiffRemoveEmphasisBgColor)
		}
		for i, r := range newRanges {
			lines[added[i]] = emphasize(lines[added[i]], r, repltheme.DiffAddEmphasisBgColor)
		}
		start = end
	}
}

func texts(lines []SpanLine, indices []int) []string {
	out := make([]string, len(indices))
	for i, index := range indices {
		var b strings.Builder
		for _, span := range lines[index] {
			b.WriteString(span.Text)
		}
		out[i] = b.String()
	}
	return out
}

// emphasize returns a copy of line with bg applied to the given byte ranges,
// splitting spans at range boundaries.
func emphasize(line SpanLine, ranges []linediff.Range, bg color.Color) SpanLine {
	if len(ranges) == 0 {
		return line
	}
	out := make(SpanLine, 0, len(line)+2*len(ranges))
	pos, ri := 0, 0
	for _, span := range line {
		spanEnd := pos + len(span.Text)
		for cut := pos; cut < spanEnd; {
			for ri < len(ranges) && ranges[ri].End <= cut {
				ri++
			}
			piece := span
			next := spanEnd
			if ri < len(ranges) && ranges[ri].Start <= cut {
				piece.Background = bg
				next = min(spanEnd, ranges[ri].End)
			} else if ri < len(ranges) {
				next = min(spanEnd, ranges[ri].Start)
			}
			piece.Text = span.Text[cut-pos : next-pos]
			out = append(out, piece)
			cut = next
		}
		pos = spanEnd
	}
	return out
}
