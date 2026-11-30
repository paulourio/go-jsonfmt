// Package scan finds the structural bytes of a JSON document: the first,
// vectorizable stage of the formatter.
//
// A Scanner walks the input in chunks. For each 64-byte block an
// architecture-specific kernel classifies every byte into six bitmasks
// (quotes, backslashes, whitespace, operators, control bytes, non-ASCII
// bytes). Portable bit arithmetic then resolves escapes and string spans and
// emits the offsets of every operator outside strings, every unescaped quote,
// and the first byte of every number or literal. Stage 2 consumes those
// offsets without touching string contents.
//
// The scanner also checks what can be checked per block: control bytes
// inside strings, escape sequences, and unterminated strings. It records
// roughly where it found one in ErrOffset and keeps going; the caller decides
// how to report the error.
package scan

import "math/bits"

const (
	// BlockSize is the number of bytes one set of masks describes.
	BlockSize = 64
	// chunkBlocks bounds how much input one call to Next classifies, which
	// keeps the mask and index buffers resident in L1/L2 cache.
	chunkBlocks = 512
	// ChunkSize is the number of input bytes one call to Next classifies.
	// Tests use it to place inputs across chunk boundaries.
	ChunkSize = chunkBlocks * BlockSize
)

// Masks holds one bit per byte of a 64-byte block; bit i describes byte i.
type Masks struct {
	Quote     uint64 // '"'
	Backslash uint64 // '\\'
	Space     uint64 // ' ', '\t', '\n', '\r'
	// Op marks bytes b with b|0x20 in {',', ':', '{', '}'}: the six JSON
	// operators plus the control bytes 0x0C and 0x1A, which are invalid
	// wherever they appear, so stage 2 rejects them when it reads the byte.
	Op   uint64
	Ctl  uint64 // b < 0x20
	High uint64 // b >= 0x80
}

// Scanner produces structural offsets for one document at a time.
// The zero value is ready for Reset.
type Scanner struct {
	src      []byte
	classify func(data []byte, out []Masks)
	next     int  // offset of the first unclassified byte
	done     bool // the end-of-input offset has been returned
	idx      []uint32
	m        []Masks
	tail     [BlockSize]byte

	prevInString uint64 // all ones if the previous block ended inside a string
	prevEscaped  uint64 // bit 0 set if the next block's first byte is escaped
	prevOther    uint64 // bit 0 set if the previous block ended inside a scalar

	// ErrOffset is -1, or the offset of an error found by the scanner. It is
	// approximate: it locates the earliest block-level evidence, not
	// necessarily the first invalid byte in document order.
	ErrOffset int
	// NonASCII is the offset of the first block containing a byte >= 0x80,
	// or len(src) when no classified block has one. Every byte before it is
	// ASCII.
	NonASCII int
}

// Reset prepares s to scan src with kernel k, reusing its buffers. Reset(nil,
// k) releases the reference to the previous input.
func (s *Scanner) Reset(src []byte, k Kernel) {
	s.src, s.classify = src, k.Classify
	s.next, s.done = 0, false
	s.prevInString, s.prevEscaped, s.prevOther = 0, 0, 0
	s.ErrOffset = -1
	s.NonASCII = len(src)
	blocks := min(chunkBlocks, (len(src)+BlockSize-1)/BlockSize+1)
	if cap(s.m) < blocks {
		s.m = make([]Masks, blocks)
		s.idx = make([]uint32, 0, blocks*BlockSize+1)
	}
}

// Next classifies the next chunk of input and returns the structural offsets
// it contains, in increasing order. The returned slice is valid until the
// next call. A chunk without structural bytes yields an empty slice, so
// callers must call Next again. The call that reaches the end of the input
// appends the offset len(src) after the chunk's own offsets, and every later
// call returns just that offset; Done reports when it has been returned.
func (s *Scanner) Next() []uint32 {
	s.idx = s.idx[:0]
	end := min(len(s.src), s.next+ChunkSize)
	full := (end - s.next) / BlockSize
	if full > 0 {
		ms := s.m[:full] // local, so structure's stores through s don't reload it
		s.classify(s.src[s.next:s.next+full*BlockSize], ms)
		for b := range ms {
			s.structure(&ms[b], s.next+b*BlockSize)
		}
		s.next += full * BlockSize
	}
	if s.next < end { // final partial block, padded with spaces
		n := copy(s.tail[:], s.src[s.next:end])
		for i := n; i < BlockSize; i++ {
			s.tail[i] = ' '
		}
		s.classify(s.tail[:], s.m[:1])
		s.structure(&s.m[0], s.next)
		s.next = end
	}
	if s.next == len(s.src) {
		if s.prevInString != 0 {
			s.fail(len(s.src))
		}
		s.idx = append(s.idx, uint32(len(s.src)))
		s.done = true
	}
	return s.idx
}

// Done reports whether Next has returned the end-of-input offset.
func (s *Scanner) Done() bool { return s.done }

// structure turns one block's masks into structural offsets.
func (s *Scanner) structure(m *Masks, base int) {
	escaped := s.escapes(m.Backslash)
	quote := m.Quote &^ escaped
	inString := prefixXor(quote) ^ s.prevInString // opening quote and contents
	s.prevInString = uint64(int64(inString) >> 63)

	if bad := m.Ctl & inString; bad != 0 {
		s.fail(base + bits.TrailingZeros64(bad))
	}
	if e := escaped & inString; e != 0 {
		s.checkEscapes(e, base)
	}
	if m.High != 0 && base < s.NonASCII {
		s.NonASCII = base
	}

	other := ^(m.Space | m.Op | inString | quote)
	starts := other &^ (other<<1 | s.prevOther)
	s.prevOther = other >> 63

	s.flatten((m.Op&^inString)|quote|starts, uint32(base))
}

// escapes returns the mask of bytes preceded by an odd-length run of
// backslashes, carrying runs across blocks (the simdjson method).
func (s *Scanner) escapes(backslash uint64) uint64 {
	if backslash == 0 {
		e := s.prevEscaped
		s.prevEscaped = 0
		return e
	}
	const even = 0x5555555555555555
	backslash &^= s.prevEscaped
	follows := backslash<<1 | s.prevEscaped
	oddStarts := backslash &^ even &^ follows
	evenSeqs, carry := bits.Add64(oddStarts, backslash, 0)
	s.prevEscaped = carry
	return (even ^ evenSeqs<<1) & follows
}

// checkEscapes validates the byte after each escaping backslash in a string.
func (s *Scanner) checkEscapes(escaped uint64, base int) {
	for ; escaped != 0; escaped &= escaped - 1 {
		p := base + bits.TrailingZeros64(escaped)
		if uint(p) >= uint(len(s.src)) { // uint: lets the compiler drop the bounds check
			s.fail(len(s.src))
			return
		}
		c := escapeClass[s.src[p]]
		if c&escSimple != 0 {
			continue
		}
		// One branch for \u and its four digits: a missing digit (input
		// too short, or a non-hex byte) clears the AND of their classes.
		if h := s.src[p:]; c&escU == 0 || len(h) < 5 ||
			escapeClass[h[1]]&escapeClass[h[2]]&escapeClass[h[3]]&escapeClass[h[4]]&escHex == 0 {
			s.fail(p)
		}
	}
}

// Classes of the byte after a backslash, and of \u's digits.
const (
	escSimple = 1 << iota // " \ / b f n r t
	escU                  // u, which takes four hex digits
	escHex                // 0-9, a-f, A-F
)

var escapeClass = func() (t [256]uint8) {
	for _, c := range []byte(`"\/bfnrt`) {
		t[c] = escSimple
	}
	t['u'] = escU
	for _, r := range []string{"09", "af", "AF"} {
		for c := r[0]; c <= r[1]; c++ {
			t[c] |= escHex
		}
	}
	return t
}()

// flatten appends the offsets of the set bits of m. Reset sizes idx for
// a whole chunk (64 offsets per block plus the sentinel), so the reslice
// never fails and the loop needs no capacity or bounds checks.
func (s *Scanner) flatten(m uint64, base uint32) {
	n := len(s.idx)
	idx := s.idx[:n+bits.OnesCount64(m)]
	for i := n; i < len(idx); i++ {
		idx[i] = base + uint32(bits.TrailingZeros64(m))
		m &= m - 1
	}
	s.idx = s.idx[:len(idx)]
}

func (s *Scanner) fail(off int) {
	if s.ErrOffset < 0 || off < s.ErrOffset {
		s.ErrOffset = off
	}
}

// prefixXor returns x with each bit i replaced by the XOR of bits 0..i.
func prefixXor(x uint64) uint64 {
	x ^= x << 1
	x ^= x << 2
	x ^= x << 4
	x ^= x << 8
	x ^= x << 16
	x ^= x << 32
	return x
}
