// Package merge implements a line-based three-way merge.
//
// The result is symmetric: ThreeWay(base, a, b) equals ThreeWay(base, b, a). Two machines
// that apply the same pair of concurrent edits in opposite order therefore end up with
// identical files.
package merge

import (
	"bytes"
	"strings"
)

// maxEditDistance bounds the diff search. Files that differ by more lines than this are
// reported as conflicts instead of consuming unbounded CPU and memory.
const maxEditDistance = 4000

// ThreeWay merges the changes base->a and base->b. ok is false when both sides changed the
// same lines differently.
//
// With unionInserts set, two different blocks inserted at the same place are both kept, in a
// fixed order. Callers must validate that such a result makes sense for the file.
func ThreeWay(base, a, b []byte, unionInserts bool) (merged []byte, ok bool) {
	switch {
	case bytes.Equal(a, b), bytes.Equal(base, b):
		return a, true
	case bytes.Equal(base, a):
		return b, true
	}
	lb, la, lr := splitLines(base), splitLines(a), splitLines(b)
	ma, ok := matchLines(lb, la, maxEditDistance)
	if !ok {
		return nil, false
	}
	mb, ok := matchLines(lb, lr, maxEditDistance)
	if !ok {
		return nil, false
	}

	var out strings.Builder
	i, ia, ib := 0, 0, 0
	for i < len(lb) || ia < len(la) || ib < len(lr) {
		if i < len(lb) && ma[i] == ia && mb[i] == ib {
			out.WriteString(lb[i])
			i, ia, ib = i+1, ia+1, ib+1
			continue
		}
		// Find the next base line that both sides kept; everything before it is one chunk.
		j := i
		for j < len(lb) && (ma[j] < 0 || mb[j] < 0) {
			j++
		}
		ja, jb := len(la), len(lr)
		if j < len(lb) {
			ja, jb = ma[j], mb[j]
		}
		cb, ca, cr := join(lb[i:j]), join(la[ia:ja]), join(lr[ib:jb])
		switch {
		case ca == cr, cr == cb:
			out.WriteString(ca)
		case ca == cb:
			out.WriteString(cr)
		case unionInserts && cb == "":
			first, second := ca, cr
			if second < first {
				first, second = second, first
			}
			out.WriteString(first)
			if !strings.HasSuffix(first, "\n") {
				out.WriteString("\n")
			}
			out.WriteString(second)
		default:
			return nil, false
		}
		i, ia, ib = j, ja, jb
	}
	return []byte(out.String()), true
}

// maxCountDistance keeps counting cheap; it is only for display.
const maxCountDistance = 1000

// CountLines returns how many lines were added and removed between two versions of a text. ok
// is false if they differ too much to tell quickly.
func CountLines(before, after []byte) (added, removed int, ok bool) {
	a, b := splitLines(before), splitLines(after)
	match, ok := matchLines(a, b, maxCountDistance)
	if !ok {
		return 0, 0, false
	}
	kept := 0
	for _, m := range match {
		if m >= 0 {
			kept++
		}
	}
	return len(b) - kept, len(a) - kept, true
}

func splitLines(s []byte) []string {
	if len(s) == 0 {
		return nil
	}
	lines := strings.SplitAfter(string(s), "\n")
	if lines[len(lines)-1] == "" {
		lines = lines[:len(lines)-1]
	}
	return lines
}

func join(lines []string) string { return strings.Join(lines, "") }

// matchLines returns, for each line of a, the index of the line of b it corresponds to in a
// shortest edit script (Myers' algorithm), or -1 if it was removed.
func matchLines(a, b []string, maxDistance int) ([]int, bool) {
	match := make([]int, len(a))
	for i := range match {
		match[i] = -1
	}
	pre := 0
	for pre < len(a) && pre < len(b) && a[pre] == b[pre] {
		match[pre] = pre
		pre++
	}
	ea, eb := len(a), len(b)
	for ea > pre && eb > pre && a[ea-1] == b[eb-1] {
		ea, eb = ea-1, eb-1
		match[ea] = eb
	}
	a, b = a[pre:ea], b[pre:eb]
	n, m := len(a), len(b)
	if n == 0 || m == 0 {
		return match, true
	}

	limit := min(n+m, maxDistance)
	v := make([]int, 2*limit+2)
	var trace [][]int
	for d := 0; d <= limit; d++ {
		// Only diagonals -d..d are touched, so storing those keeps the trace at O(D^2).
		trace = append(trace, append([]int(nil), v[limit-d:limit+d+1]...))
		for k := -d; k <= d; k += 2 {
			var x int
			if k == -d || (k != d && v[limit+k-1] < v[limit+k+1]) {
				x = v[limit+k+1]
			} else {
				x = v[limit+k-1] + 1
			}
			y := x - k
			for x < n && y < m && a[x] == b[y] {
				x, y = x+1, y+1
			}
			v[limit+k] = x
			if x >= n && y >= m {
				backtrack(trace, n, m, pre, match)
				return match, true
			}
		}
	}
	return nil, false
}

func backtrack(trace [][]int, x, y, offset int, match []int) {
	for d := len(trace) - 1; d >= 0; d-- {
		v := trace[d] // v[k+d] is the furthest x on diagonal k before step d
		at := func(k int) int {
			if k < -d || k > d {
				return -1
			}
			return v[k+d]
		}
		k := x - y
		prevX, prevY := 0, 0
		if d > 0 {
			prevK := k - 1
			if k == -d || (k != d && at(k-1) < at(k+1)) {
				prevK = k + 1
			}
			prevX = at(prevK)
			prevY = prevX - prevK
		}
		for x > prevX && y > prevY {
			x, y = x-1, y-1
			match[offset+x] = offset + y
		}
		x, y = prevX, prevY
	}
}
