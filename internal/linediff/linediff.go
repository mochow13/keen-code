// Package linediff computes line-based diffs that stay minimal for scattered
// edits and place ambiguous insertions/deletions at readable boundaries.
package linediff

import "strings"

type Kind uint8

const (
	Equal Kind = iota
	Delete
	Insert
)

// Line is a single diff line. Old and New are 1-based line numbers; zero
// means the line does not exist on that side. Text excludes the trailing "\n".
type Line struct {
	Kind Kind
	Old  int
	New  int
	Text string
}

type Hunk struct {
	OldStart, OldCount int
	NewStart, NewCount int
	Lines              []Line
}

// Compute returns unified-diff hunks with the given number of context lines.
func Compute(oldContent, newContent string, context int) []Hunk {
	a, b := splitLines(oldContent), splitLines(newContent)
	ids := make(map[string]int, len(a)+len(b))
	d := &differ{a: intern(ids, a), b: intern(ids, b)}
	d.compare(0, len(a), 0, len(b))
	shiftChanges(d.changes, a, b)
	return buildHunks(a, b, d.changes, max(context, 0))
}

func splitLines(s string) []string {
	if s == "" {
		return nil
	}
	lines := strings.SplitAfter(s, "\n")
	if lines[len(lines)-1] == "" {
		lines = lines[:len(lines)-1]
	}
	return lines
}

// intern maps lines to integer ids so the diff compares ints, not strings.
func intern(ids map[string]int, lines []string) []int {
	out := make([]int, len(lines))
	for i, l := range lines {
		id, ok := ids[l]
		if !ok {
			id = len(ids)
			ids[l] = id
		}
		out[i] = id
	}
	return out
}

// change replaces a[a0:a1] with b[b0:b1].
type change struct {
	a0, a1, b0, b1 int
}

func buildHunks(a, b []string, changes []change, context int) []Hunk {
	var hunks []Hunk
	var h *Hunk
	lastA, lastB := 0, 0
	addEqual := func(ai, bi, n int) {
		for k := range n {
			h.Lines = append(h.Lines, Line{Kind: Equal, Old: ai + k + 1, New: bi + k + 1, Text: trimEOL(a[ai+k])})
		}
		h.OldCount += n
		h.NewCount += n
	}
	for _, c := range changes {
		if h != nil && c.a0 <= lastA+2*context {
			addEqual(lastA, lastB, c.a0-lastA)
		} else {
			if h != nil {
				addEqual(lastA, lastB, min(context, len(a)-lastA))
				hunks = append(hunks, *h)
			}
			n := min(context, c.a0-lastA)
			h = &Hunk{OldStart: c.a0 - n + 1, NewStart: c.b0 - n + 1}
			addEqual(c.a0-n, c.b0-n, n)
		}
		for i := c.a0; i < c.a1; i++ {
			h.Lines = append(h.Lines, Line{Kind: Delete, Old: i + 1, Text: trimEOL(a[i])})
		}
		for j := c.b0; j < c.b1; j++ {
			h.Lines = append(h.Lines, Line{Kind: Insert, New: j + 1, Text: trimEOL(b[j])})
		}
		h.OldCount += c.a1 - c.a0
		h.NewCount += c.b1 - c.b0
		lastA, lastB = c.a1, c.b1
	}
	if h != nil {
		addEqual(lastA, lastB, min(context, len(a)-lastA))
		hunks = append(hunks, *h)
	}
	return hunks
}

func trimEOL(s string) string {
	return strings.TrimSuffix(s, "\n")
}
