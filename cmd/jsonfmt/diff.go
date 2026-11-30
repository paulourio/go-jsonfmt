package main

import (
	"fmt"
	"strconv"
	"strings"
)

// The unified diff of -d, after bqfmt's (bqlang/cmd/bqfmt/diff.go).

type diffOp byte

const (
	diffEqual  diffOp = ' '
	diffDelete diffOp = '-'
	diffInsert diffOp = '+'
)

type diffLine struct {
	op   diffOp
	text string
}

type diffHunk struct {
	oldStart, oldCount int
	newStart, newCount int
	lines              []diffLine
}

const (
	diffContextLines = 3
	// maxLCSCells bounds the longest-common-subsequence table (4 bytes a
	// cell) for the lines between the common prefix and suffix. Beyond it
	// the diff deletes every old line and inserts every new one: still
	// correct, only less minimal. Reformatting minified JSON changes every
	// line anyway.
	maxLCSCells = 4_000_000
)

// unifiedDiff returns the unified diff from oldText to newText for file
// name, or "" when they are equal.
func unifiedDiff(name, oldText, newText string) string {
	if oldText == newText {
		return ""
	}
	oldLines, oldNoNL := splitLines(oldText)
	newLines, newNoNL := splitLines(newText)
	edits := lineEdits(oldLines, newLines)

	var b strings.Builder
	fmt.Fprintf(&b, "--- %s.orig\n+++ %s\n", name, name)
	for _, h := range hunks(edits, diffContextLines) {
		writeHunk(&b, h, len(oldLines), oldNoNL, len(newLines), newNoNL)
	}
	return b.String()
}

func writeHunk(b *strings.Builder, h diffHunk, oldLen int, oldNoNL bool, newLen int, newNoNL bool) {
	fmt.Fprintf(b, "@@ -%s +%s @@\n", diffRange(h.oldStart, h.oldCount), diffRange(h.newStart, h.newCount))
	oldIdx, newIdx := h.oldStart-1, h.newStart-1
	const noNL = "\\ No newline at end of file\n"
	for _, l := range h.lines {
		b.WriteByte(byte(l.op))
		b.WriteString(l.text)
		b.WriteByte('\n')
		switch l.op {
		case diffEqual:
			oldIdx++
			newIdx++
			if oldIdx == oldLen && oldNoNL && newIdx == newLen && newNoNL {
				b.WriteString(noNL)
			}
		case diffDelete:
			if oldIdx++; oldIdx == oldLen && oldNoNL {
				b.WriteString(noNL)
			}
		case diffInsert:
			if newIdx++; newIdx == newLen && newNoNL {
				b.WriteString(noNL)
			}
		}
	}
}

// splitLines splits s into lines and reports whether its last line lacks
// a newline.
func splitLines(s string) ([]string, bool) {
	if s == "" {
		return nil, false
	}
	return strings.Split(strings.TrimSuffix(s, "\n"), "\n"), !strings.HasSuffix(s, "\n")
}

// lineEdits returns the edit script from a to b: their common prefix and
// suffix, and a longest-common-subsequence diff of the middle.
func lineEdits(a, b []string) []diffLine {
	prefix := 0
	for prefix < len(a) && prefix < len(b) && a[prefix] == b[prefix] {
		prefix++
	}
	aEnd, bEnd := len(a), len(b)
	for aEnd > prefix && bEnd > prefix && a[aEnd-1] == b[bEnd-1] {
		aEnd--
		bEnd--
	}
	edits := make([]diffLine, 0, len(a)+len(b))
	for _, l := range a[:prefix] {
		edits = append(edits, diffLine{diffEqual, l})
	}
	edits = append(edits, middleEdits(a[prefix:aEnd], b[prefix:bEnd])...)
	for _, l := range a[aEnd:] {
		edits = append(edits, diffLine{diffEqual, l})
	}
	return edits
}

func middleEdits(a, b []string) []diffLine {
	n, m := len(a), len(b)
	if n*m > maxLCSCells {
		edits := make([]diffLine, 0, n+m)
		for _, l := range a {
			edits = append(edits, diffLine{diffDelete, l})
		}
		for _, l := range b {
			edits = append(edits, diffLine{diffInsert, l})
		}
		return edits
	}
	// lcs[i*stride+j] is the LCS length of a[i:] and b[j:].
	stride := m + 1
	lcs := make([]int32, (n+1)*stride)
	for i := n - 1; i >= 0; i-- {
		for j := m - 1; j >= 0; j-- {
			if a[i] == b[j] {
				lcs[i*stride+j] = lcs[(i+1)*stride+j+1] + 1
			} else {
				lcs[i*stride+j] = max(lcs[(i+1)*stride+j], lcs[i*stride+j+1])
			}
		}
	}
	edits := make([]diffLine, 0, n+m)
	i, j := 0, 0
	for i < n && j < m {
		switch {
		case a[i] == b[j]:
			edits = append(edits, diffLine{diffEqual, a[i]})
			i++
			j++
		case lcs[(i+1)*stride+j] >= lcs[i*stride+j+1]:
			edits = append(edits, diffLine{diffDelete, a[i]})
			i++
		default:
			edits = append(edits, diffLine{diffInsert, b[j]})
			j++
		}
	}
	for ; i < n; i++ {
		edits = append(edits, diffLine{diffDelete, a[i]})
	}
	for ; j < m; j++ {
		edits = append(edits, diffLine{diffInsert, b[j]})
	}
	return edits
}

// hunks groups the changes of edits, with ctx lines of context around each,
// merging groups whose context overlaps.
func hunks(edits []diffLine, ctx int) []diffHunk {
	type span struct{ start, end int }
	var spans []span
	for i, e := range edits {
		if e.op == diffEqual {
			continue
		}
		s, end := max(0, i-ctx), min(len(edits), i+ctx+1)
		if len(spans) > 0 && s <= spans[len(spans)-1].end {
			spans[len(spans)-1].end = end
		} else {
			spans = append(spans, span{s, end})
		}
	}
	// 1-based line numbers in each file at every edit index.
	oldPos, newPos := make([]int, len(edits)+1), make([]int, len(edits)+1)
	o, n := 1, 1
	for i, e := range edits {
		oldPos[i], newPos[i] = o, n
		if e.op != diffInsert {
			o++
		}
		if e.op != diffDelete {
			n++
		}
	}
	oldPos[len(edits)], newPos[len(edits)] = o, n

	hs := make([]diffHunk, 0, len(spans))
	for _, sp := range spans {
		h := diffHunk{
			oldStart: oldPos[sp.start], oldCount: oldPos[sp.end] - oldPos[sp.start],
			newStart: newPos[sp.start], newCount: newPos[sp.end] - newPos[sp.start],
			lines: edits[sp.start:sp.end],
		}
		if h.oldCount == 0 {
			h.oldStart--
		}
		if h.newCount == 0 {
			h.newStart--
		}
		hs = append(hs, h)
	}
	return hs
}

func diffRange(start, count int) string {
	if count == 1 {
		return strconv.Itoa(start)
	}
	return fmt.Sprintf("%d,%d", start, count)
}
