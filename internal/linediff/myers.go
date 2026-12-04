package linediff

// maxCost bounds the edit distance searched per subproblem before splitting
// heuristically. The bound is local to each recursive box, so distant edits
// are still diffed exactly.
const maxCost = 1024

type differ struct {
	a, b    []int
	changes []change
}

// compare records the changes between a[aLo:aHi] and b[bLo:bHi], in order,
// using Myers' linear-space divide-and-conquer algorithm.
func (d *differ) compare(aLo, aHi, bLo, bHi int) {
	for aLo < aHi && bLo < bHi && d.a[aLo] == d.b[bLo] {
		aLo++
		bLo++
	}
	for aLo < aHi && bLo < bHi && d.a[aHi-1] == d.b[bHi-1] {
		aHi--
		bHi--
	}
	if aLo == aHi || bLo == bHi {
		if aLo < aHi || bLo < bHi {
			d.emit(change{aLo, aHi, bLo, bHi})
		}
		return
	}
	x0, y0, x1, y1 := d.midpoint(aLo, aHi, bLo, bHi)
	d.compare(aLo, x0, bLo, y0)
	d.compare(x0, x1, y0, y1)
	d.compare(x1, aHi, y1, bHi)
}

// emit appends c, merging it into the previous change when they touch.
func (d *differ) emit(c change) {
	if n := len(d.changes); n > 0 && d.changes[n-1].a1 == c.a0 && d.changes[n-1].b1 == c.b0 {
		d.changes[n-1].a1, d.changes[n-1].b1 = c.a1, c.b1
		return
	}
	d.changes = append(d.changes, c)
}

// midpoint returns the middle segment of a shortest edit path through the
// box. The segment holds at most one edit, so recursing on it is cheap.
func (d *differ) midpoint(left, right, top, bottom int) (int, int, int, int) {
	n, m := right-left, bottom-top
	delta := n - m
	limit := min((n+m+1)/2, maxCost)
	off := limit + 1
	vf := make([]int, 2*limit+3)
	vb := make([]int, 2*limit+3)
	vf[off+1] = left
	vb[off+1] = bottom
	odd := delta%2 != 0

	for D := 0; D <= limit; D++ {
		for k := D; k >= -D; k -= 2 {
			var x, px int
			if k == -D || (k != D && vf[off+k-1] < vf[off+k+1]) {
				px = vf[off+k+1]
				x = px
			} else {
				px = vf[off+k-1]
				x = px + 1
			}
			y := top + (x - left) - k
			py := y
			if D != 0 && x == px {
				py = y - 1
			}
			for x < right && y < bottom && d.a[x] == d.b[y] {
				x++
				y++
			}
			vf[off+k] = x
			if c := k - delta; odd && c >= -(D-1) && c <= D-1 && y >= vb[off+c] {
				return px, py, x, y
			}
		}
		for c := D; c >= -D; c -= 2 {
			var y, py int
			if c == -D || (c != D && vb[off+c-1] > vb[off+c+1]) {
				py = vb[off+c+1]
				y = py
			} else {
				py = vb[off+c-1]
				y = py - 1
			}
			k := c + delta
			x := left + (y - top) + k
			px := x
			if D != 0 && y == py {
				px = x + 1
			}
			for x > left && y > top && d.a[x-1] == d.b[y-1] {
				x--
				y--
			}
			vb[off+c] = y
			if !odd && k >= -D && k <= D && x <= vf[off+k] {
				return x, y, px, py
			}
		}
	}

	// Too expensive: split at the furthest point the forward search reached.
	bestX, bestY, best := -1, -1, -1
	for k := -limit; k <= limit; k += 2 {
		x := vf[off+k]
		y := top + (x - left) - k
		if x <= right && y >= top && y <= bottom {
			if p := (x - left) + (y - top); p > best && p < n+m {
				bestX, bestY, best = x, y, p
			}
		}
	}
	return bestX, bestY, bestX, bestY
}
