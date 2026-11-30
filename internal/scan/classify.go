package scan

import "encoding/binary"

// Kernel is one implementation of block classification. Classify fills
// out[i] with the masks of data[64*i : 64*i+64]; len(data) must equal
// 64*len(out). Every kernel produces identical masks.
type Kernel struct {
	Name     string
	Classify func(data []byte, out []Masks)
}

// Kernels returns the kernels this CPU can run, slowest first: "scalar"
// (a table lookup per byte, the baseline), "swar" (portable, eight bytes per
// uint64), then the architecture's SIMD kernel when built with
// GOEXPERIMENT=simd ("avx2" on amd64, "neon" on arm64).
func Kernels() []Kernel {
	ks := []Kernel{{"scalar", classifyScalar}, {"swar", classifySWAR}}
	if k, ok := archKernel(); ok {
		ks = append(ks, k)
	}
	return ks
}

// Best returns the fastest kernel this CPU can run.
func Best() Kernel {
	ks := Kernels()
	return ks[len(ks)-1]
}

// Lookup returns the kernel with the given name, if this CPU can run it.
func Lookup(name string) (Kernel, bool) {
	for _, k := range Kernels() {
		if k.Name == name {
			return k, true
		}
	}
	return Kernel{}, false
}

const (
	lsb  = 0x0101010101010101
	msb  = 0x8080808080808080
	low7 = 0x7F7F7F7F7F7F7F7F
)

// classifySWAR classifies eight bytes per uint64.
//
// For a byte b < 0x80 and a constant c < 0x80, (b^c)+0x7F has its high bit
// clear exactly when b == c, and no byte carries into the next. The low
// seven bits of every byte (x7) and "b < 0x80" (hx) are therefore computed
// once per word, each comparison costs an XOR and an ADD, and a set of
// comparisons is the AND of the sums.
func classifySWAR(data []byte, out []Masks) {
	_ = data[:len(out)*BlockSize]
	for b := range out {
		blk := data[b*BlockSize : b*BlockSize+BlockSize]
		var m Masks
		for w := range BlockSize / 8 {
			x := binary.LittleEndian.Uint64(blk[w*8:])
			hx := ^x & msb
			x7 := x & low7
			y7 := x7 | 0x2020202020202020 // low bits of b|0x20
			sh := uint(w * 8)
			m.Quote |= movemask(hx&^ne7(x7, '"')) << sh
			m.Backslash |= movemask(hx&^ne7(x7, '\\')) << sh
			m.Space |= movemask(hx&^(ne7(x7, ' ')&ne7(x7, '\t')&ne7(x7, '\n')&ne7(x7, '\r'))) << sh
			m.Op |= movemask(hx&^(ne7(y7, ',')&ne7(y7, ':')&ne7(y7, '{')&ne7(y7, '}'))) << sh
			m.Ctl |= movemask(hx&^(x7+0x6060606060606060)) << sh // x7 >= 0x20
			m.High |= movemask(x&msb) << sh
		}
		out[b] = m
	}
}

// ne7 sets the high bit of each byte of x7 (seven-bit bytes) that differs
// from c < 0x80.
func ne7(x7 uint64, c byte) uint64 { return x7 ^ lsb*uint64(c) + low7 }

// movemask gathers the high bit of each byte into the low 8 bits.
func movemask(x uint64) uint64 {
	return (x >> 7) * 0x0102040810204080 >> 56
}

// Byte classes for classifyScalar, one bit per Masks field.
const (
	clsQuote = 1 << iota
	clsBackslash
	clsSpace
	clsOp
	clsCtl
	clsHigh
)

var classes = func() (t [256]uint8) {
	for c := range 256 {
		b := byte(c)
		switch b {
		case '"':
			t[c] |= clsQuote
		case '\\':
			t[c] |= clsBackslash
		case ' ', '\t', '\n', '\r':
			t[c] |= clsSpace
		}
		if y := b | 0x20; y == ',' || y == ':' || y == '{' || y == '}' {
			t[c] |= clsOp
		}
		if b < 0x20 {
			t[c] |= clsCtl
		}
		if b >= 0x80 {
			t[c] |= clsHigh
		}
	}
	return t
}()

// classifyScalar is the byte-at-a-time baseline: one table lookup per byte.
// It exists to measure what SWAR and SIMD buy; Best never returns it.
func classifyScalar(data []byte, out []Masks) {
	_ = data[:len(out)*BlockSize]
	for b := range out {
		var m Masks
		for i, c := range data[b*BlockSize : b*BlockSize+BlockSize] {
			k := uint64(classes[c])
			m.Quote |= (k & 1) << i
			m.Backslash |= (k >> 1 & 1) << i
			m.Space |= (k >> 2 & 1) << i
			m.Op |= (k >> 3 & 1) << i
			m.Ctl |= (k >> 4 & 1) << i
			m.High |= (k >> 5 & 1) << i
		}
		out[b] = m
	}
}
