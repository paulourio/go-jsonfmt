package scan

import (
	"encoding/binary"
	"math/rand/v2"
	"testing"
)

// A scalar model of classifyNEON (classify_arm64.go), step by step, so that
// its lane arithmetic is checked on hosts that cannot run arm64 code; the
// kernel itself runs only in tests on an arm64 machine. Each archsimd
// operation follows its doc comment: ConcatAddPairs(x, y) = [x0+x1, x2+x3,
// ..., y0+y1, ...] (wrapping per lane), ConcatEven(x, y) = [x0, x2, ...,
// y0, y2, ...], ConcatOdd the odd lanes, LookupOrZero(t, i) = t[i] for
// i < 16, else 0; reshapes are little-endian. Keep it in step with the
// kernel.
type v16 [16]uint8

func lanesU32(v v16) [4]uint32 {
	var r [4]uint32
	for i := range r {
		r[i] = binary.LittleEndian.Uint32(v[4*i:])
	}
	return r
}

func fromU32(r [4]uint32) (v v16) {
	for i := range r {
		binary.LittleEndian.PutUint32(v[4*i:], r[i])
	}
	return v
}

func lanesU16(v v16) [8]uint16 {
	var r [8]uint16
	for i := range r {
		r[i] = binary.LittleEndian.Uint16(v[2*i:])
	}
	return r
}

func fromU16(r [8]uint16) (v v16) {
	for i := range r {
		binary.LittleEndian.PutUint16(v[2*i:], r[i])
	}
	return v
}

func addp32(x, y v16) v16 {
	a, b := lanesU32(x), lanesU32(y)
	return fromU32([4]uint32{a[0] + a[1], a[2] + a[3], b[0] + b[1], b[2] + b[3]})
}

func addp16(x, y v16) v16 {
	a, b := lanesU16(x), lanesU16(y)
	var r [8]uint16
	for i := range 4 {
		r[i] = a[2*i] + a[2*i+1]
		r[4+i] = b[2*i] + b[2*i+1]
	}
	return fromU16(r)
}

func modelWeigh(m [16]bool) (v v16) {
	for i, b := range m {
		if b {
			v[i] = bitWeights16[i]
		}
	}
	return v
}

var bitWeights16 = [16]uint8{1, 2, 4, 8, 16, 32, 64, 128, 1, 2, 4, 8, 16, 32, 64, 128}

func modelFold(a, b, c, d [16]bool) v16 {
	return addp16(addp32(modelWeigh(a), modelWeigh(b)), addp32(modelWeigh(c), modelWeigh(d)))
}

func modelPack2(x, y v16) (uint64, uint64) {
	var ev, od v16
	for i := range 8 {
		ev[i], ev[8+i] = x[2*i], y[2*i]
		od[i], od[8+i] = x[2*i+1], y[2*i+1]
	}
	var r v16
	for i := range r {
		r[i] = ev[i] | od[i]
	}
	return binary.LittleEndian.Uint64(r[:8]), binary.LittleEndian.Uint64(r[8:])
}

func lut16Model(entries map[byte]byte) [16]uint8 {
	var t [16]uint8
	for i := range t {
		t[i] = ^uint8(i)
	}
	for lo, c := range entries {
		t[lo] = c
	}
	return t
}

func modelNEON(blk []byte) Masks {
	sp := lut16Model(map[byte]byte{0x0: ' ', 0x9: '\t', 0xA: '\n', 0xD: '\r'})
	op := lut16Model(map[byte]byte{0xC: ',', 0xA: ':', 0xB: '{', 0xD: '}'})
	var q, bs, s, o, ctl, hi [4][16]bool
	for k := range 4 {
		for i := range 16 {
			x := blk[16*k+i]
			idx := x & 0x0F
			y := x | 0x20
			q[k][i] = x == '"'
			bs[k][i] = x == '\\'
			s[k][i] = sp[idx] == x
			o[k][i] = op[idx] == y
			ctl[k][i] = x < 0x20 // the kernel's Less(bit5)
			hi[k][i] = x >= 0x80
		}
	}
	f := func(m [4][16]bool) v16 { return modelFold(m[0], m[1], m[2], m[3]) }
	var m Masks
	m.Quote, m.Backslash = modelPack2(f(q), f(bs))
	m.Space, m.Op = modelPack2(f(s), f(o))
	m.Ctl, m.High = modelPack2(f(ctl), f(hi))
	return m
}

// TestNEONModel checks the model against the reference classifier on random
// blocks and on every byte value repeated across a block.
func TestNEONModel(t *testing.T) {
	r := rand.New(rand.NewPCG(5, 5))
	for it := range 200000 {
		blk := randomInput(r, BlockSize)
		if it < 256 {
			for i := range blk {
				blk[i] = byte(it)
			}
		}
		if got, want := modelNEON(blk), refMasks(blk); got != want {
			t.Fatalf("%q:\n got %+v\nwant %+v", blk, got, want)
		}
	}
}
