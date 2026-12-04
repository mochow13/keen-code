package linediff

const maxShift = 100

// shiftChanges slides pure insertions and deletions within runs of repeated
// lines to the position with the best indentation-based boundary score, as
// VS Code does, so e.g. an inserted function keeps its closing brace.
func shiftChanges(changes []change, a, b []string) {
	for i := range changes {
		c := &changes[i]
		isDelete := c.b0 == c.b1
		if !isDelete && c.a0 != c.a1 {
			continue
		}
		prevA, prevB, nextA, nextB := 0, 0, len(a), len(b)
		if i > 0 {
			prevA, prevB = changes[i-1].a1, changes[i-1].b1
		}
		if i+1 < len(changes) {
			nextA, nextB = changes[i+1].a0, changes[i+1].b0
		}
		seq, other, start, end, pos, prev, next := b, a, c.b0, c.b1, c.a0, prevB, nextB
		if isDelete {
			seq, other, start, end, pos, prev, next = a, b, c.a0, c.a1, c.b0, prevA, nextA
		}

		up := 0
		for up < maxShift && start-up-1 >= prev && seq[start-up-1] == seq[end-up-1] {
			up++
		}
		down := 0
		for down < maxShift && end+down < next && seq[start+down] == seq[end+down] {
			down++
		}
		if up == 0 && down == 0 {
			continue
		}

		best, bestScore := 0, -1<<31
		for delta := -up; delta <= down; delta++ {
			score := boundaryScore(seq, start+delta) + boundaryScore(seq, end+delta) + 2*boundaryScore(other, pos+delta)
			if score > bestScore {
				best, bestScore = delta, score
			}
		}
		c.a0 += best
		c.a1 += best
		c.b0 += best
		c.b1 += best
	}
}

// boundaryScore rates the boundary before lines[i]; boundaries next to
// blank or less-indented lines score higher.
func boundaryScore(lines []string, i int) int {
	score := 1000
	if i > 0 {
		score -= indentation(lines[i-1])
	}
	if i < len(lines) {
		score -= indentation(lines[i])
	}
	return score
}

func indentation(s string) int {
	n := 0
	for n < len(s) && (s[n] == ' ' || s[n] == '\t') {
		n++
	}
	return n
}
