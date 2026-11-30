package jsonfmt

import (
	"slices"
	"unicode/utf8"
	"unsafe"

	"github.com/paulourio/go-jsonfmt/internal/scan"
)

type kind uint8

const (
	kindString kind = iota
	kindNumber
	kindLiteral // true, false, null
	kindArray
	kindObject
)

// Saturation points of the tape's narrow fields. A saturated width or count
// belongs to a container far wider than widthLimit, which no layout writes
// inline, packs, or tabulates; a saturated complexity exceeds complexityLimit.
// So comparisons against them stay correct, and code that needs an exact
// member count walks the members by skip pointer instead.
const (
	satWidth = 1 << 30
	satCplx  = 0xFF
	satCount = 1<<20 - 1
)

// tok is one tape entry: a scalar, an object key, or a container followed by
// its subtree. Object members appear as a key tok then the value's entries.
type tok struct {
	off   uint32 // offset of the first byte in src
	n     uint32 // scalar: byte length; container: tape index just past its subtree
	width uint32 // rune width of the value written inline, saturating at satWidth
	info  uint32 // kind | complexity<<4 | count<<12
}

func (t *tok) kind() kind { return kind(t.info & 0xF) }

// cplx is the nesting depth below this value: 0 for scalars and empty
// containers, 1 for containers of scalars, and so on (saturating).
func (t *tok) cplx() int { return int(t.info >> 4 & satCplx) }

// count is the number of elements or members (saturating).
func (t *tok) count() int { return int(t.info >> 12) }

func (t *tok) isContainer() bool { return t.kind() >= kindArray }

// text returns the source text of a scalar or key (not of a container, whose
// n is a tape index).
func (t *tok) text(src []byte) []byte { return src[t.off : t.off+t.n] }

// padsBrackets reports whether a container of this complexity is written
// inline with spaces inside its brackets, as in [ [1], [2] ]. The tape's
// widths and the printer must agree on it.
func padsBrackets(cplx int) bool { return cplx >= 2 }

// frame accumulates measurements of an open container.
type frame struct {
	at    int // tape index of the container
	width uint64
	cplx  int
	count int
	close byte
}

// builder validates a document and records its tape: it runs stage 1 (its
// scanner) and stage 2, which checks the grammar over the structural offsets
// and measures inline widths.
type builder struct {
	kernel scan.Kernel
	sc     scan.Scanner
	src    []byte
	idx    []uint32
	i      int
	tape   []tok
	stack  []frame
}

// build reports whether src is a single valid JSON value, leaving its tape
// in b.tape. When it is not, the reference validator describes why.
func (b *builder) build(src []byte) bool {
	b.reset(src)
	return b.parse() && b.sc.ErrOffset < 0 // the scanner checks string contents
}

// errOffset is roughly where the scanner found invalid string contents.
func (b *builder) errOffset() int { return max(b.sc.ErrOffset, 0) }

func (b *builder) reset(src []byte) {
	b.src = src
	b.idx, b.i = nil, 0
	b.tape = b.tape[:0]
	b.stack = b.stack[:0]
	b.sc.Reset(src, b.kernel)
}

// release drops the references to the last document, and the tape if one
// document grew it beyond keep bytes.
func (b *builder) release(keep int) {
	b.reset(nil)
	if cap(b.tape)*int(unsafe.Sizeof(tok{})) > keep {
		b.tape = nil
	}
}

// push appends t to the tape.
func (b *builder) push(t tok) {
	if len(b.tape) == cap(b.tape) {
		b.grow()
	}
	b.tape = append(b.tape, t)
}

// grow makes room for more entries. On a tape that has none yet, it
// estimates the whole document's entries from stage 1's first chunk: every
// entry takes at least two structural offsets (a scalar's start and the
// separator after it, a string's quotes, a container's brackets), so half
// the chunk's offsets, scaled to the input, covers a document of uniform
// density. The estimate is capped at maxTapeBytesPerInputByte, so that a
// dense first chunk ahead of one huge string cannot reserve far more than
// the input's size. Later calls double the tape: append alone grows a large
// slice by about 1.25 times, which allocated about five times the final
// tape on the way. grow is kept out of line, off the path of every push.
//
//go:noinline
func (b *builder) grow() {
	n := len(b.tape)
	if n == 0 {
		chunk := uint64(max(min(len(b.src), scan.ChunkSize), 1))
		n = int(uint64(len(b.idx)) * uint64(len(b.src)) / (2 * chunk))
		n = min(n+n/8, len(b.src)*maxTapeBytesPerInputByte/int(unsafe.Sizeof(tok{})))
	}
	b.tape = slices.Grow(b.tape, max(n, 64))
}

// maxTapeBytesPerInputByte bounds the first tape allocation; the densest
// benchmark document, minified nested objects, needs 2.9.
const maxTapeBytesPerInputByte = 4

// next returns the offset of the next structural byte, or len(src) at end.
// A chunk may hold no structural bytes at all (inside a string longer than
// a chunk, or in a run of whitespace), so it refills until one does; the
// scanner always ends with the len(src) sentinel.
func (b *builder) next() int {
	if b.i >= len(b.idx) {
		b.refill()
	}
	b.i++
	return int(b.idx[b.i-1]) // this shape stays within the inlining budget
}

// refill loads the next chunk that holds a structural offset. It is kept
// out of next so that next inlines into the grammar loop.
func (b *builder) refill() {
	for b.idx, b.i = b.sc.Next(), 0; len(b.idx) == 0; {
		b.idx = b.sc.Next()
	}
}

// at returns src[p], or 0 at the end of input. (The uint compares here and
// in the number scanner let the compiler prove the index in range and drop
// its bounds check, since p could otherwise be negative.)
func (b *builder) at(p int) byte {
	if uint(p) < uint(len(b.src)) {
		return b.src[p]
	}
	return 0
}

// parse runs stage 2 over the whole document. It reports whether the
// grammar holds; string contents are the scanner's job.
func (b *builder) parse() bool {
	p := b.next()
	for {
		var opened, ok, done bool
		if p, opened, ok = b.value(p); !ok {
			return false
		}
		if opened {
			continue // p is at the first member's value
		}
		if p, ok, done = b.afterValue(p); !ok || done {
			return ok
		}
	}
}

// value consumes the value at p and returns the offset after it. When the
// value opens a non-empty container, it reports opened and returns the
// offset of the first member's value instead.
func (b *builder) value(p int) (next int, opened, ok bool) {
	switch c := b.at(p); c {
	case '[', '{':
		return b.open(p, c)
	case '"':
		next, width, ok := b.str(p)
		b.complete(width, 0)
		return next, false, ok
	default:
		width, ok := b.scalar(p)
		b.complete(width, 0)
		return b.next(), false, ok
	}
}

// open starts the container whose bracket c is at p.
func (b *builder) open(p int, c byte) (next int, opened, ok bool) {
	if len(b.stack) == maxNesting {
		return p, false, false
	}
	k, closer := kindArray, byte(']')
	if c == '{' {
		k, closer = kindObject, '}'
	}
	b.stack = append(b.stack, frame{at: len(b.tape), close: closer})
	b.push(tok{off: uint32(p), info: uint32(k)})
	p = b.next()
	if b.at(p) == closer {
		b.complete(b.closeTop())
		return b.next(), false, true
	}
	if k == kindObject {
		p, ok = b.key(p)
		return p, true, ok
	}
	return p, true, true
}

// complete adds a finished value's measurements to the open container.
func (b *builder) complete(width uint32, cplx int) {
	if len(b.stack) == 0 {
		return
	}
	top := &b.stack[len(b.stack)-1]
	top.width += uint64(width)
	top.cplx = max(top.cplx, cplx)
	top.count++
}

// afterValue consumes the closing brackets and the comma (and key) that
// follow a completed value, leaving p at the next value. It reports done at
// the end of the top-level value.
func (b *builder) afterValue(p int) (next int, ok, done bool) {
	for {
		if len(b.stack) == 0 {
			return p, p == len(b.src), true
		}
		top := &b.stack[len(b.stack)-1]
		switch b.at(p) {
		case ',':
			p = b.next()
			if top.close == '}' {
				p, ok = b.key(p)
				return p, ok, false
			}
			return p, true, false
		case top.close: // at returns 0 past the end, and close is never 0
			p = b.next()
			b.complete(b.closeTop())
		default:
			return p, false, false
		}
	}
}

// key consumes an object key and its colon, returning the offset after them.
func (b *builder) key(p int) (int, bool) {
	if b.at(p) != '"' {
		return p, false
	}
	p, width, ok := b.str(p)
	if !ok || b.at(p) != ':' {
		return p, false
	}
	b.stack[len(b.stack)-1].width += uint64(width) + 2 // `"key": `
	return b.next(), true
}

// str records the string opening at p and returns the offset after it. Its
// width is its byte length when it lies before the first non-ASCII block;
// otherwise it is its rune count, one per invalid byte.
func (b *builder) str(p int) (next int, width uint32, ok bool) {
	q := b.next()
	if q >= len(b.src) { // unterminated
		return q, 0, false
	}
	width = uint32(q + 1 - p)
	if q >= b.sc.NonASCII {
		width = uint32(runeCount(b.src[p : q+1]))
	}
	b.push(tok{off: uint32(p), n: uint32(q + 1 - p), width: width, info: uint32(kindString)})
	return b.next(), width, true
}

// runeCount is utf8.RuneCount without its allocation: in Go 1.27,
// RuneCount converts the bytes after the first non-ASCII one to a string,
// which copies them to the heap when they exceed 32 bytes.
// RuneCountInString over a view of the same bytes counts identically.
func runeCount(s []byte) int {
	return utf8.RuneCountInString(unsafe.String(unsafe.SliceData(s), len(s)))
}

// scalar records the number or literal starting at p.
func (b *builder) scalar(p int) (uint32, bool) {
	end, k := scanNumber(b.src, p), kindNumber
	if end < 0 {
		end, k = scanLiteral(b.src, p), kindLiteral
		if end < 0 {
			return 0, false
		}
	}
	if uint(end) < uint(len(b.src)) && !delimiter[b.src[end]] {
		return 0, false
	}
	n := uint32(end - p)
	b.push(tok{off: uint32(p), n: n, width: n, info: uint32(k)})
	return n, true
}

// closeTop pops the innermost container, finalizes its tape entry, and
// returns its width and complexity.
func (b *builder) closeTop() (uint32, int) {
	f := b.stack[len(b.stack)-1]
	b.stack = b.stack[:len(b.stack)-1]
	width, cplx := uint64(2), 0 // brackets
	if f.count > 0 {
		width += f.width + 2*uint64(f.count-1) // ", " separators
		cplx = f.cplx + 1
		if padsBrackets(cplx) {
			width += 2
		}
	}
	t := &b.tape[f.at]
	t.n = uint32(len(b.tape))
	t.width = uint32(min(width, satWidth))
	t.info |= uint32(min(cplx, satCplx))<<4 | uint32(min(f.count, satCount))<<12
	return t.width, cplx
}

// scanNumber returns the end of the number starting at p, or -1.
func scanNumber(src []byte, p int) int {
	if uint(p) < uint(len(src)) && src[p] == '-' {
		p++
	}
	switch {
	case uint(p) < uint(len(src)) && src[p] == '0':
		p++
	case uint(p) < uint(len(src)) && isDigit(src[p]):
		p = skipDigits(src, p)
	default:
		return -1
	}
	if uint(p) < uint(len(src)) && src[p] == '.' {
		if p++; uint(p) >= uint(len(src)) || !isDigit(src[p]) {
			return -1
		}
		p = skipDigits(src, p)
	}
	if uint(p) < uint(len(src)) && src[p]|0x20 == 'e' {
		p++
		if uint(p) < uint(len(src)) && (src[p] == '+' || src[p] == '-') {
			p++
		}
		if uint(p) >= uint(len(src)) || !isDigit(src[p]) {
			return -1
		}
		p = skipDigits(src, p)
	}
	return p
}

func skipDigits(src []byte, p int) int {
	for uint(p) < uint(len(src)) && isDigit(src[p]) {
		p++
	}
	return p
}

// scanLiteral returns the end of the true, false or null at p, or -1.
func scanLiteral(src []byte, p int) int {
	rest := src[p:]
	switch {
	case len(rest) >= 4 && string(rest[:4]) == "true", len(rest) >= 4 && string(rest[:4]) == "null":
		return p + 4
	case len(rest) >= 5 && string(rest[:5]) == "false":
		return p + 5
	}
	return -1
}

// delimiter marks the bytes that may follow a number or literal.
var delimiter = func() (t [256]bool) {
	for _, c := range []byte(" \t\n\r,:[]{}\"") {
		t[c] = true
	}
	return t
}()
