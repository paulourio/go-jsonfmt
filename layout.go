package jsonfmt

import (
	"fmt"
	"math"
	"slices"
)

const spaces = "                                                                "

// printer writes the tape according to the options. Every method that
// writes a value starts at the current cursor, after any indentation and
// key, and stops at the end of the value's last line, so callers own the
// newlines and commas between siblings. A method that lays out a container
// takes the container's nesting level; its members sit one level deeper.
type printer struct {
	opt  Options
	src  []byte
	tape []tok
	out  []byte

	shapes    []*rowShape // pool for the shapes of one table or compact array (see columns)
	nshapes   int         // shapes in use
	indentCap int         // nesting levels that add indentation (see Options.Indent)
	ratio     int         // output bound: ratio*len(src) + slack bytes; -1 for none
	slack     int         // outputSlack; tests lower it to land on the bound
	limitAt   int         // len(out) beyond which the output bound is exceeded
}

// outputLimit is the panic value that unwinds the printer's recursion when
// the output passes its bound. print recovers it; it never escapes print.
type outputLimit struct{}

// print appends the layout of tape to dst, or returns dst and an error
// wrapping ErrOutputTooLarge. The bound is checked once per line, so memory
// use can exceed it by up to one line (at most about the input's size).
func (p *printer) print(dst, src []byte, tape []tok) (out []byte, err error) {
	p.src, p.tape = src, tape
	p.limitAt = math.MaxInt
	if p.ratio > 0 {
		// ratio <= outputRatioLimit and len(src) <= MaxInputSize, so
		// ratio*len(src) fits; the sum with len(dst) saturates.
		p.limitAt = satAdd(len(dst), p.ratio*len(src)+p.slack)
	}
	p.out = p.reserve(dst, int(tape[0].width))
	defer func() {
		if r := recover(); r != nil {
			if _, ok := r.(outputLimit); !ok {
				panic(r)
			}
			out, err = dst, p.limitError(len(dst), len(src))
		}
	}()
	p.value(0, 0, 0)
	p.out = append(p.out, '\n')
	if len(p.out) > p.limitAt {
		return dst, p.limitError(len(dst), len(src))
	}
	return p.out, nil
}

// reserve returns dst with room for the output when it lacks room for the
// root's inline width w, which the output never undercuts: an expanded
// layout replaces the spaces after separators with newlines and
// indentation. Over the benchmark documents w is 54% to 91% of the output,
// so twice w usually leaves nothing to grow. Without the reservation, a
// one-shot Format, which starts from nil, grew the output by append's
// steps of about 1.25 times and allocated several times its size on the
// way. A dst with room for w is left alone, so a caller's buffer that fits
// the output is never reallocated.
func (p *printer) reserve(dst []byte, w int) []byte {
	if cap(dst)-len(dst) >= w {
		return dst
	}
	// On 64-bit platforms w <= MaxInputSize, so 2*uint(w) does not overflow,
	// and limitAt >= len(dst).
	return slices.Grow(dst, int(min(2*uint(w), uint(p.limitAt-len(dst)))))
}

func (p *printer) limitError(dstLen, srcLen int) error {
	return fmt.Errorf("%w: more than %d bytes (MaxOutputRatio %d times %d input bytes, plus %d)",
		ErrOutputTooLarge, p.limitAt-dstLen, p.ratio, srcLen, p.slack)
}

// release drops the references to the last document, and any row shape
// that grew beyond keep bytes.
func (p *printer) release(keep int) {
	p.src, p.tape, p.out = nil, nil, nil
	p.releaseShapes(keep)
}

// value writes value i, of nesting level level, in the first layout that
// applies. used is the width already taken on the value's first line,
// including the comma the caller writes after it.
func (p *printer) value(i, level, used int) {
	t := &p.tape[i]
	switch {
	case !t.isContainer():
		p.scalar(t)
	case t.count() == 0, t.cplx() <= p.opt.MaxInlineComplexity && used+int(t.width) <= p.opt.Width && !p.hasSplitArray(i):
		p.inline(i)
	case t.kind() == kindArray && p.compact(i, level):
	case p.table(i, level):
	default:
		p.members(i, level)
	}
}

// inline writes the value on the current line.
func (p *printer) inline(i int) {
	t := &p.tape[i]
	if !t.isContainer() {
		p.scalar(t)
		return
	}
	open, closer := brackets(t.kind())
	if t.count() == 0 {
		p.out = append(p.out, open, closer)
		return
	}
	pad := padsBrackets(t.cplx())
	p.out = append(p.out, open)
	if pad {
		p.out = append(p.out, ' ')
	}
	end := int(t.n)
	for j := i + 1; j < end; {
		if j > i+1 {
			p.out = append(p.out, ',', ' ')
		}
		if t.kind() == kindObject {
			p.key(j)
			p.out = append(p.out, ':', ' ')
			j++
		}
		if c := &p.tape[j]; c.isContainer() { // recurse only into containers
			p.inline(j)
			j = int(c.n)
		} else {
			p.scalar(c)
			j++
		}
	}
	if pad {
		p.out = append(p.out, ' ')
	}
	p.out = append(p.out, closer)
}

// members writes container i expanded: each member on its own line, laid
// out by value. Object values are aligned when the key widths differ by at
// most MaxKeyPadding.
func (p *printer) members(i, level int) {
	t := &p.tape[i]
	object := t.kind() == kindObject
	open, closer := brackets(t.kind())
	end := int(t.n)
	keyW := 0
	if object {
		keyW = p.alignedKeyWidth(i)
	}
	p.out = append(p.out, open)
	for j := i + 1; j < end; {
		p.newline(level + 1)
		used := p.indentW(level + 1)
		if object {
			used += p.prefix(j, keyW)
			j++
		}
		next := p.skip(j)
		more := next < end
		p.value(j, level+1, used+btoi(more))
		if more {
			p.out = append(p.out, ',')
		}
		j = next
	}
	p.newline(level)
	p.out = append(p.out, closer)
}

// alignedKeyWidth returns the width to pad object i's keys to, or 0 when
// they should not be aligned.
func (p *printer) alignedKeyWidth(i int) int {
	t := &p.tape[i]
	lo, hi := math.MaxInt, 0
	for j := i + 1; j < int(t.n); j = p.skip(j + 1) {
		w := int(p.tape[j].width)
		lo, hi = min(lo, w), max(hi, w)
	}
	if hi-lo > p.opt.MaxKeyPadding {
		return 0
	}
	return hi
}

// prefix writes `"key": ` padded so the value starts after keyW+2 columns,
// and returns the columns used.
func (p *printer) prefix(k, keyW int) int {
	p.key(k)
	p.out = append(p.out, ':', ' ')
	w := int(p.tape[k].width)
	p.pad(keyW - w) // writes nothing unless keyW > w
	return max(w, keyW) + 2
}

func (p *printer) key(k int) { p.scalar(&p.tape[k]) }

// scalar writes a scalar or key token as it appears in the source.
func (p *printer) scalar(t *tok) {
	p.out = append(p.out, t.text(p.src)...)
}

// compact writes array i, at the given nesting level, with several elements
// per line, aligned in columns when the elements share a shape. It reports
// false, writing nothing, when the array is not a good fit.
func (p *printer) compact(i, level int) bool {
	t := &p.tape[i]
	o := &p.opt
	if o.MaxCompactArrayComplexity == 0 || t.cplx() > o.MaxCompactArrayComplexity ||
		t.count() < o.MinCompactArrayRowItems {
		return false
	}
	avail := o.Width - p.indentW(level+1)
	if avail < 0 || p.hasSplitArray(i) {
		return false
	}
	rowItems := max(1, o.MinCompactArrayRowItems)
	tmpl, aligned := p.elementTemplate(i, avail, avail/rowItems-2)
	itemW := tmpl.width
	if !aligned {
		// Packed at natural widths: every element, with its comma, must fit
		// a line by itself, or a long element would run past Width.
		var ok bool
		if itemW, ok = p.elementsFit(i, avail); !ok {
			return false
		}
	}
	// (itemW+2) * rowItems > avail, written to avoid overflow.
	if itemW+2 > avail/rowItems {
		return false
	}

	p.out = append(p.out, '[')
	end, remaining, pending := int(t.n), -1, 0
	for j, r := i+1, 0; j < end; r++ {
		next := p.skip(j)
		w := int(p.tape[j].width)
		if aligned {
			w = tmpl.width
		}
		need := w + 2*btoi(next < end)
		if remaining < need {
			p.newline(level + 1)
			remaining, pending = avail, 0
		}
		p.pad(pending)
		pending = 0
		if aligned {
			pending = p.cell(j, r, &tmpl, next < end)
		} else {
			p.inline(j)
			if next < end {
				p.out = append(p.out, ',')
			}
		}
		pending++ // the space before the next element on this line
		remaining -= need
		j = next
	}
	p.newline(level)
	p.out = append(p.out, ']')
	return true
}

// elementsFit reports whether every element of array i, with the comma
// after it, is at most avail wide, and returns their exact average width
// (without separators), avoiding the tape's saturated width and count.
func (p *printer) elementsFit(i, avail int) (avgW int, ok bool) {
	end := int(p.tape[i].n)
	sum, n := 0, 0
	for j := i + 1; j < end; {
		next := p.skip(j)
		w := int(p.tape[j].width)
		if w+btoi(next < end) > avail {
			return 0, false
		}
		sum += w
		n++
		j = next
	}
	return sum / n, true
}

// template describes how to align a set of sibling values: as one column
// (scalars), or as rows of a shared shape (containers).
type template struct {
	width int       // width of every aligned value
	col   column    // scalars: the column
	shape *rowShape // containers: the row shape, from columns
}

// elementTemplate measures the elements of array i for compact layout, each
// at most avail wide inline, pruning nested shapes to make each at most fit
// wide (see columns). It reports false when they do not share a shape; they
// are then packed at their natural widths.
func (p *printer) elementTemplate(i, avail, fit int) (template, bool) {
	t := &p.tape[i]
	first := &p.tape[i+1]
	if first.isContainer() {
		sh, ok := p.columns(i, p.opt.MaxCompactArrayComplexity, avail, fit)
		if !ok {
			return template{}, false
		}
		return template{width: sh.width, shape: sh}, true
	}
	tmpl := template{col: newColumn(-1, 0)}
	for j := i + 1; j < int(t.n); j++ {
		if p.tape[j].isContainer() || (p.tape[j].kind() == kindNumber) != (first.kind() == kindNumber) {
			return template{}, false
		}
		tmpl.col.add(&p.tape[j], p.src)
	}
	tmpl.width = tmpl.col.width()
	return tmpl, true
}

// cell writes element j, the array's r-th, aligned by tmpl, plus a comma if
// requested, and returns the padding still owed after it (written only if
// more follows on the line, so lines never end in spaces).
func (p *printer) cell(j, r int, tmpl *template, comma bool) int {
	if tmpl.shape != nil {
		p.row(tmpl.shape, r)
		if comma {
			p.out = append(p.out, ',')
		}
		return 0
	}
	left, right := tmpl.col.pads(&p.tape[j], p.src)
	p.pad(left)
	p.inline(j)
	if comma {
		p.out = append(p.out, ',')
	}
	return right
}

// newline ends the current line and indents the next one. It is also where
// the output bound is enforced: checking once per line bounds the overshoot
// to one line.
func (p *printer) newline(level int) {
	if len(p.out) > p.limitAt {
		panic(outputLimit{})
	}
	p.out = append(p.out, '\n')
	p.pad(p.indentW(level))
}

// indentW is the indentation width at a nesting level: Indent per level up
// to indentCap levels, then constant.
func (p *printer) indentW(level int) int {
	return min(level, p.indentCap) * p.opt.Indent
}

func (p *printer) pad(n int) {
	for n > 0 {
		k := min(n, len(spaces))
		p.out = append(p.out, spaces[:k]...)
		n -= k
	}
}

// skip returns the tape index after value j.
func (p *printer) skip(j int) int {
	if t := &p.tape[j]; t.isContainer() {
		return int(t.n)
	}
	return j + 1
}

// splitArray reports whether container i is a multi-element array that
// SplitArrayElementItems forbids from placing multiple elements on one line:
// at least two elements, with some direct element being a container of at
// least SplitArrayElementItems members.
func (p *printer) splitArray(i int) bool {
	k := p.opt.SplitArrayElementItems
	if k == 0 {
		return false
	}
	t := &p.tape[i]
	if t.kind() != kindArray || t.cplx() < 2 || t.count() < 2 {
		return false
	}
	for j := i + 1; j < int(t.n); j = p.skip(j) {
		if c := &p.tape[j]; c.isContainer() && c.count() >= k {
			return true
		}
	}
	return false
}

// hasSplitArray reports whether container i is, or contains, an array that
// SplitArrayElementItems forbids from placing multiple elements on one line.
// Its fast path stays within the inlining budget so disabled runs pay no call.
func (p *printer) hasSplitArray(i int) bool {
	if p.opt.SplitArrayElementItems == 0 {
		return false
	}
	return p.hasSplitArraySlow(i)
}

func (p *printer) hasSplitArraySlow(i int) bool {
	t := &p.tape[i]
	if t.cplx() < 2 {
		return false
	}
	if t.cplx() == 2 {
		// Every splitting array has cplx >= 2 and every strict ancestor has
		// cplx >= 3, so no strict descendant of a cplx == 2 container can split.
		return p.splitArray(i)
	}
	for j := i; j < int(t.n); j++ {
		if p.tape[j].cplx() >= 2 && p.splitArray(j) {
			return true
		}
	}
	return false
}

func brackets(k kind) (byte, byte) {
	if k == kindObject {
		return '{', '}'
	}
	return '[', ']'
}

func btoi(b bool) int {
	if b {
		return 1
	}
	return 0
}

// satAdd returns a+b for non-negative a and b, saturating at math.MaxInt.
func satAdd(a, b int) int {
	if a > math.MaxInt-b {
		return math.MaxInt
	}
	return a + b
}
