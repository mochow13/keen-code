package linediff

import (
	"strings"
	"unicode"
	"unicode/utf8"
)

// Range is a half-open byte range [Start, End) within one line.
type Range struct {
	Start, End int
}

const (
	// maxInlineBytes skips word diffs for huge rewritten blocks, where the
	// whole block is new anyway and the work would only slow rendering.
	maxInlineBytes = 8 << 10
	// Blocks sharing less than this percentage of their non-blank text are
	// unrelated rewrites; scattered matches there would only add noise.
	minInlineSimilarity = 30
)

// Inline finds the changed words between a block of removed lines and the
// added lines that replaced it. It returns byte ranges per line, or nil when
// the blocks share too little for a word-level comparison to help.
func Inline(oldLines, newLines []string) (oldRanges, newRanges [][]Range) {
	if len(oldLines) == 0 || len(newLines) == 0 {
		return nil, nil
	}
	oldText, newText := strings.Join(oldLines, "\n"), strings.Join(newLines, "\n")
	if len(oldText)+len(newText) > maxInlineBytes {
		return nil, nil
	}
	a, b := tokenize(oldText), tokenize(newText)
	ids := make(map[string]int)
	d := &differ{a: intern(ids, a), b: intern(ids, b)}
	d.compare(0, len(a), 0, len(b))

	offA, offB := offsets(a), offsets(b)
	oldChanged := make([]Range, len(d.changes))
	newChanged := make([]Range, len(d.changes))
	changed := 0
	for i, c := range d.changes {
		oldChanged[i] = Range{offA[c.a0], offA[c.a1]}
		newChanged[i] = Range{offB[c.b0], offB[c.b1]}
		changed += nonBlank(oldText[oldChanged[i].Start:oldChanged[i].End]) + nonBlank(newText[newChanged[i].Start:newChanged[i].End])
	}
	total := nonBlank(oldText) + nonBlank(newText)
	if (total-changed)*100 < total*minInlineSimilarity {
		return nil, nil
	}
	return perLine(oldText, len(oldLines), oldChanged), perLine(newText, len(newLines), newChanged)
}

// tokenize splits text into words, runs of spaces or tabs, and single other
// characters, so changes are reported at word granularity.
func tokenize(s string) []string {
	var tokens []string
	for i := 0; i < len(s); {
		r, size := utf8.DecodeRuneInString(s[i:])
		j := i + size
		switch {
		case isWordRune(r):
			for j < len(s) {
				r, size := utf8.DecodeRuneInString(s[j:])
				if !isWordRune(r) {
					break
				}
				j += size
			}
		case isBlank(s[i]):
			for j < len(s) && isBlank(s[j]) {
				j++
			}
		}
		tokens = append(tokens, s[i:j])
		i = j
	}
	return tokens
}

func isWordRune(r rune) bool {
	return r == '_' || unicode.IsLetter(r) || unicode.IsDigit(r) || unicode.IsMark(r)
}

func isBlank(c byte) bool {
	return c == ' ' || c == '\t'
}

func nonBlank(s string) int {
	n := 0
	for i := 0; i < len(s); i++ {
		if !isBlank(s[i]) && s[i] != '\n' {
			n++
		}
	}
	return n
}

func offsets(tokens []string) []int {
	out := make([]int, len(tokens)+1)
	for i, t := range tokens {
		out[i+1] = out[i] + len(t)
	}
	return out
}

// perLine splits ranges over newline-joined text into per-line ranges and
// joins neighbours separated only by spaces, so a changed phrase reads as one
// highlight instead of several.
func perLine(text string, lineCount int, ranges []Range) [][]Range {
	out := make([][]Range, lineCount)
	line, lineStart := 0, 0
	advance := func(pos int) {
		for line < lineCount-1 {
			end := lineStart + strings.IndexByte(text[lineStart:], '\n')
			if pos <= end {
				return
			}
			line, lineStart = line+1, end+1
		}
	}
	for _, r := range ranges {
		for start := r.Start; start < r.End; {
			advance(start)
			lineEnd := len(text)
			if i := strings.IndexByte(text[start:], '\n'); i >= 0 {
				lineEnd = start + i
			}
			end := min(r.End, lineEnd)
			if end > start {
				add(&out[line], text[lineStart:], Range{start - lineStart, end - lineStart})
			}
			start = end + 1
		}
	}
	return out
}

func add(ranges *[]Range, line string, r Range) {
	if n := len(*ranges); n > 0 {
		last := &(*ranges)[n-1]
		if strings.Trim(line[last.End:r.Start], " \t") == "" {
			last.End = r.End
			return
		}
	}
	*ranges = append(*ranges, r)
}
