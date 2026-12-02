package jsonfmt

import (
	"bytes"
	"math"
	"unsafe"
)

// column measures one column of a table, or the single column of a compact
// array of scalars.
type column struct {
	key   int // tape index of a key naming this column, or -1
	keyW  int
	valW  int  // widest value
	intW  int  // widest integer part, for decimal alignment
	fracW int  // widest fraction part including the point
	num   bool // every value is a number
	exp   bool // some number has an exponent, so right-align instead
	nest  bool // every value is a container, so the column may get a shape
	n     int  // values measured so far

	// sub is the shape the column's values are written in, so that their
	// members line up too, or nil to write them inline (see nestColumns).
	sub *rowShape
}

func newColumn(key, keyW int) column { return column{key: key, keyW: keyW, num: true, nest: true} }

// add measures value t of document src.
func (c *column) add(t *tok, src []byte) {
	c.n++
	c.valW = max(c.valW, int(t.width))
	c.nest = c.nest && t.isContainer()
	if t.kind() != kindNumber {
		c.num = false
		return
	}
	iw, fw, e := numberParts(t.text(src))
	c.intW, c.fracW, c.exp = max(c.intW, iw), max(c.fracW, fw), c.exp || e
}

// width is the width of every value in the column once padded.
func (c *column) width() int {
	switch {
	case c.sub != nil:
		return c.sub.width
	case c.num && !c.exp:
		return c.intW + c.fracW
	}
	return c.valW
}

// fieldW is the column's width in a row: key, value and comma slot.
func (c *column) fieldW(last bool) int {
	w := c.width() + btoi(!last)
	if c.key >= 0 {
		w += c.keyW + 2
	}
	return w
}

// pads returns the spaces to write before and after scalar t of document
// src: numbers align on the decimal point (or right-align when some number
// has an exponent), everything else aligns left.
func (c *column) pads(t *tok, src []byte) (left, right int) {
	w := int(t.width)
	switch {
	case c.num && !c.exp:
		iw, fw, _ := numberParts(t.text(src))
		return c.intW - iw, c.fracW - fw
	case c.num:
		return c.valW - w, 0
	default:
		return 0, c.valW - w
	}
}

// numberParts splits a number literal into its integer part's width and the
// width of the rest, and reports whether it has an exponent. It is one
// byte loop rather than bytes.IndexAny plus IndexByte, which cost several
// calls per (short) number and kept it from inlining.
func numberParts(s []byte) (intW, fracW int, exp bool) {
	intW = len(s)
	for i, c := range s {
		switch c {
		case '.':
			intW = i
		case 'e', 'E':
			return len(s), 0, true
		}
	}
	return intW, len(s) - intW, false
}

// colIndexThreshold is the column count above which findColumn switches from
// a linear scan to a hash map, keeping wide tables linear in the input while
// avoiding map overhead for typical tables.
const colIndexThreshold = 32

// rowShape is the column layout shared by the rows of one table or compact
// array, or by the values of one nested column. columns builds it, and it is
// read-only afterwards: row writes any row of it, in any order.
type rowShape struct {
	rows      []uint32 // tape index of each row
	cols      []column
	colIdx    map[string]int // key -> first column index when len(cols) > colIndexThreshold
	colIdxCap int            // high-water entry count of colIdx, for releaseShapes
	slots     []slot         // the members of every row, row by row
	starts    []uint32       // index in slots of each row's first member
	pad       bool           // rows get bracket padding (some row nests containers)
	width     int            // width of every row
	minW      int            // monotonic lower bound on flat rowWidth during measure
	depth     int            // levels of nested shapes below this one
}

// slot places one row member in its column.
type slot struct {
	at  uint32 // tape index of the member's value
	col uint32 // its column
	nth uint32 // its position among the column's values: its row in col.sub
}

// members returns the slots of row r.
func (sh *rowShape) members(r int) []slot {
	end := len(sh.slots)
	if r+1 < len(sh.starts) {
		end = int(sh.starts[r+1])
	}
	return sh.slots[sh.starts[r]:end]
}

// rowWidth is the width of every row written by row.
func (sh *rowShape) rowWidth() int {
	w := 2 // brackets
	if sh.pad {
		w += 2 // a space inside each bracket
	}
	w += len(sh.cols) - 1 // a space between fields
	for c := range sh.cols {
		w += sh.cols[c].fieldW(c == len(sh.cols)-1)
	}
	return w
}

// addCol appends a column to sh and advances its minimum flat row width.
func (sh *rowShape) addCol(key, keyW int) int {
	if len(sh.cols) > 0 {
		sh.minW += 2 // ", " before this column
	}
	sh.minW++ // every column receives at least one value of width >= 1
	if key >= 0 {
		sh.minW += keyW + 2 // `"key": `
	}
	sh.cols = append(sh.cols, newColumn(key, keyW))
	return len(sh.cols) - 1
}

// newShape returns an empty shape from the printer's pool.
func (p *printer) newShape() *rowShape {
	if p.nshapes == len(p.shapes) {
		p.shapes = append(p.shapes, new(rowShape))
	}
	sh := p.shapes[p.nshapes]
	p.nshapes++
	sh.rows, sh.cols, sh.slots, sh.starts = sh.rows[:0], sh.cols[:0], sh.slots[:0], sh.starts[:0]
	if len(sh.colIdx) > 0 {
		clear(sh.colIdx)
	}
	sh.pad, sh.width, sh.minW, sh.depth = false, 0, 0, 0
	return sh
}

// releaseShapes clears references to the last document's source bytes and
// drops any shape—or the whole pool—whose retained buffers exceed keep bytes.
func (p *printer) releaseShapes(keep int) {
	total := cap(p.shapes) * int(unsafe.Sizeof((*rowShape)(nil)))
	for _, sh := range p.shapes {
		if len(sh.colIdx) > 0 {
			clear(sh.colIdx)
		}
		n := int(unsafe.Sizeof(rowShape{})) +
			cap(sh.rows)*int(unsafe.Sizeof(uint32(0))) +
			cap(sh.cols)*int(unsafe.Sizeof(column{})) +
			cap(sh.slots)*int(unsafe.Sizeof(slot{})) +
			cap(sh.starts)*int(unsafe.Sizeof(uint32(0))) +
			sh.colIdxCap*32
		if n > keep {
			*sh = rowShape{}
			n = int(unsafe.Sizeof(rowShape{}))
		}
		total += n
	}
	if total > keep {
		clear(p.shapes)
		p.shapes = nil
	}
}

// table writes container i, at the given nesting level, with its members as
// rows of aligned columns, one per line. It reports false, writing nothing,
// when the members are not similar enough or the rows do not fit.
func (p *printer) table(i, level int) bool {
	o := &p.opt
	t := &p.tape[i]
	if o.MaxTableRowComplexity == 0 || t.count() < 2 {
		return false
	}
	object := t.kind() == kindObject
	keyW := 0
	if object {
		lo := math.MaxInt
		for j := i + 1; j < int(t.n); j = p.skip(j + 1) {
			w := int(p.tape[j].width)
			lo, keyW = min(lo, w), max(keyW, w)
		}
		if keyW-lo > o.MaxKeyPadding {
			return false
		}
	}
	used := p.indentW(level+1) + btoi(object)*(keyW+2)
	avail := o.Width - used - 1 // trailing comma
	if avail < 2 {
		return false
	}
	sh, ok := p.columns(i, o.MaxTableRowComplexity, avail, avail)
	if !ok || sh.width > avail {
		return false
	}
	open, closer := brackets(t.kind())
	p.out = append(p.out, open)
	end := int(t.n)
	for j, r := i+1, 0; j < end; r++ {
		p.newline(level + 1)
		if object {
			p.prefix(j, keyW)
			j++
		}
		p.row(sh, r)
		if j = p.skip(j); j < end {
			p.out = append(p.out, ',')
		}
	}
	p.newline(level)
	p.out = append(p.out, closer)
	return true
}

// columns measures the rows of container i, its elements or its member
// values when i is an object, into a row shape. Rows must be all non-empty
// arrays or all non-empty objects, nest at most limit deep, and each fit in
// avail columns inline; object rows must list their keys in column order,
// because rows are never reordered.
//
// When the nested shapes widen the rows past fit, columns drops nesting
// levels, deepest first, until the rows fit or no nested shape is left, as
// FracturedJson's TableTemplate.TryToFit does; the caller checks the final
// width. The shape, and the nested shapes of its columns, come from the
// printer's pool, which the next columns call reuses; writing rows never
// calls columns.
func (p *printer) columns(i, limit, avail, fit int) (*rowShape, bool) {
	t := &p.tape[i]
	step := btoi(t.kind() == kindObject) // skip parent keys
	for depth := limit; ; {
		p.nshapes = 0
		sh := p.newShape()
		for j := i + 1 + step; j < int(t.n); j = p.skip(j) + step {
			sh.rows = append(sh.rows, uint32(j))
		}
		if !p.measure(sh, limit, avail, depth) {
			return sh, false
		}
		if sh.width <= fit || sh.depth == 0 {
			return sh, true
		}
		depth = sh.depth - 1
	}
}

// measure builds shape sh for its rows, with nested shapes at most depth
// levels deep; see columns.
func (p *printer) measure(sh *rowShape, limit, avail, depth int) bool {
	widest := -1
	var rowKind kind
	for _, j := range sh.rows {
		r := &p.tape[j]
		if !r.isContainer() || r.count() == 0 || r.cplx() > limit || int(r.width) > avail ||
			(widest >= 0 && r.kind() != rowKind) || p.hasSplitArray(int(j)) {
			return false
		}
		rowKind = r.kind()
		sh.pad = sh.pad || padsBrackets(r.cplx())
		if widest < 0 || r.count() > p.tape[widest].count() {
			widest = int(j)
		}
	}
	if widest < 0 {
		return false
	}
	sh.minW = 2 + 2*btoi(sh.pad)
	if !p.seedColumns(sh, widest, rowKind, avail) {
		return false
	}
	for _, j := range sh.rows {
		if !p.mapRow(sh, int(j), rowKind, avail) {
			return false
		}
	}
	if sh.rowWidth() > avail {
		return false
	}
	if depth > 0 {
		p.nestColumns(sh, limit, avail, depth-1)
	}
	sh.width = sh.rowWidth()
	return true
}

// seedColumns creates one column per member of row j, the widest row. It
// stops early and reports false if the minimum row width already exceeds avail.
func (p *printer) seedColumns(sh *rowShape, j int, k kind, avail int) bool {
	r := &p.tape[j]
	for m := j + 1; m < int(r.n); m = p.skip(m) {
		if k == kindObject {
			sh.addCol(m, int(p.tape[m].width))
			m++
		} else {
			sh.addCol(-1, 0)
		}
		if sh.minW > avail {
			return false
		}
	}
	return true
}

// mapRow records the members of row j in their columns, adding columns for
// unseen keys, and measures the values. It reports false when the row's
// keys are not in column order or when the minimum row width exceeds avail.
func (p *printer) mapRow(sh *rowShape, j int, k kind, avail int) bool {
	sh.starts = append(sh.starts, uint32(len(sh.slots)))
	r := &p.tape[j]
	last := -1
	for m := j + 1; m < int(r.n); m = p.skip(m) {
		c := last + 1
		if k == kindObject {
			c = p.findColumn(sh, m, c)
			m++
		} else if c == len(sh.cols) {
			sh.addCol(-1, 0)
		}
		if c <= last {
			return false
		}
		col := &sh.cols[c]
		prevMin := max(col.valW, 1)
		sh.slots = append(sh.slots, slot{at: uint32(m), col: uint32(c), nth: uint32(col.n)})
		col.add(&p.tape[m], p.src)
		if col.valW > prevMin {
			sh.minW += col.valW - prevMin
		}
		if sh.minW > avail {
			return false
		}
		last = c
	}
	return true
}

// findColumn returns the column named by key k, trying guess first, or
// appends a new column for it.
func (p *printer) findColumn(sh *rowShape, k, guess int) int {
	name := p.tape[k].text(p.src)
	if guess < len(sh.cols) && bytes.Equal(p.tape[sh.cols[guess].key].text(p.src), name) {
		return guess
	}
	if len(sh.cols) > colIndexThreshold {
		return p.findColumnIndexed(sh, k, name)
	}
	for c := range sh.cols {
		if bytes.Equal(p.tape[sh.cols[c].key].text(p.src), name) {
			return c
		}
	}
	return sh.addCol(k, int(p.tape[k].width))
}

// findColumnIndexed looks up or adds key k via sh.colIdx, keeping wide
// tables O(N). Keys view p.src directly; releaseShapes clears the map so
// no reference outlives Append.
func (p *printer) findColumnIndexed(sh *rowShape, k int, name []byte) int {
	if len(sh.colIdx) == 0 {
		if sh.colIdx == nil {
			sh.colIdx = make(map[string]int, len(sh.cols)*2)
		}
		for c := range sh.cols {
			b := p.tape[sh.cols[c].key].text(p.src)
			s := unsafe.String(unsafe.SliceData(b), len(b))
			if _, ok := sh.colIdx[s]; !ok {
				sh.colIdx[s] = c
			}
		}
		sh.colIdxCap = max(sh.colIdxCap, len(sh.colIdx))
	}
	if c, ok := sh.colIdx[string(name)]; ok {
		return c
	}
	c := sh.addCol(k, int(p.tape[k].width))
	sh.colIdx[unsafe.String(unsafe.SliceData(name), len(name))] = c
	sh.colIdxCap = max(sh.colIdxCap, len(sh.colIdx))
	return c
}

// nestColumns gives each column whose values are all containers a shape of
// its own, so that their members line up across rows as well, as in
// FracturedJson's recursive table templates. A column whose values do not
// share a shape keeps writing them inline, padded to the widest.
func (p *printer) nestColumns(sh *rowShape, limit, avail, depth int) {
	hasNest := false
	for c := range sh.cols {
		if sh.cols[c].nest {
			sh.cols[c].sub = p.newShape()
			hasNest = true
		}
	}
	if !hasNest {
		return
	}
	for _, s := range sh.slots {
		if sub := sh.cols[s.col].sub; sub != nil {
			sub.rows = append(sub.rows, s.at)
		}
	}
	for c := range sh.cols {
		sub := sh.cols[c].sub
		if sub == nil {
			continue
		}
		if p.measure(sub, limit, avail, depth) {
			sh.depth = max(sh.depth, sub.depth+1)
		} else {
			sh.cols[c].sub = nil
		}
	}
}

// row writes row r of shape sh on the current line: each member in its
// column, and blanks for the columns the row lacks.
func (p *printer) row(sh *rowShape, r int) {
	k := p.tape[sh.rows[r]].kind()
	open, closer := brackets(k)
	members := sh.members(r)

	p.out = append(p.out, open)
	owed := btoi(sh.pad)
	last := len(sh.cols) - 1
	for c := range sh.cols {
		col := &sh.cols[c]
		if c > 0 {
			owed++ // the space between fields
		}
		if len(members) == 0 || int(members[0].col) != c {
			owed += col.fieldW(c == last) // a column this row lacks
			continue
		}
		s := members[0]
		members = members[1:]
		p.pad(owed)
		if k == kindObject {
			p.key(int(s.at) - 1) // the key precedes its value on the tape
			p.out = append(p.out, ':', ' ')
		}
		right := 0
		if col.sub != nil {
			p.row(col.sub, int(s.nth))
		} else {
			var left int
			left, right = col.pads(&p.tape[s.at], p.src)
			p.pad(left)
			p.inline(int(s.at))
		}
		if len(members) > 0 {
			p.out = append(p.out, ',')
		} else if c != last {
			right++ // the unused comma slot
		}
		owed = right
	}
	p.pad(owed + btoi(sh.pad))
	p.out = append(p.out, closer)
}
