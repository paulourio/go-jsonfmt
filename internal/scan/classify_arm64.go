//go:build goexperiment.simd && arm64

package scan

import "simd/archsimd"

func archKernel() (Kernel, bool) { return Kernel{"neon", classifyNEON}, true }

// bitWeights selects bit i%8 in lane i, the first step of a NEON movemask.
var bitWeights = [16]uint8{1, 2, 4, 8, 16, 32, 64, 128, 1, 2, 4, 8, 16, 32, 64, 128}

// Nibble tables for TBL (archsimd LookupOrZero), indexed by b&0x0F. Entry i
// holds the only class member whose low nibble is i; other entries hold ^i,
// whose low nibble differs from i, so no byte with that low nibble can
// equal it. (Unlike VPSHUFB, TBL does not zero lanes whose index has the
// high bit set, so a 0xFF filler would falsely match the byte 0xFF.)
var (
	spaceLUT16 = lut16(map[byte]byte{0x0: ' ', 0x9: '\t', 0xA: '\n', 0xD: '\r'})
	opLUT16    = lut16(map[byte]byte{0xC: ',', 0xA: ':', 0xB: '{', 0xD: '}'}) // compared with b|0x20
)

func lut16(entries map[byte]byte) [16]uint8 {
	var t [16]uint8
	for i := range t {
		t[i] = ^uint8(i)
	}
	for lo, c := range entries {
		t[lo] = c
	}
	return t
}

// classifyNEON classifies four 16-byte quarters per block with NEON:
// compares for single bytes and ranges, TBL nibble lookups for whitespace
// and operators (b|0x20 keeps the low nibble, so both share one index), and
// a movemask built from pairwise adds.
func classifyNEON(data []byte, out []Masks) {
	data = data[:len(out)*BlockSize]
	w := archsimd.LoadUint8x16Array(&bitWeights)
	spaceT := archsimd.LoadUint8x16Array(&spaceLUT16)
	opT := archsimd.LoadUint8x16Array(&opLUT16)
	low4 := archsimd.BroadcastUint8x16(0x0F)
	quote := archsimd.BroadcastUint8x16('"')
	backslash := archsimd.BroadcastUint8x16('\\')
	bit5 := archsimd.BroadcastUint8x16(0x20)
	highMin := archsimd.BroadcastUint8x16(0x80)

	for b := range out {
		blk := (*[BlockSize]byte)(data)
		data = data[BlockSize:]
		x0 := archsimd.LoadUint8x16Array((*[16]uint8)(blk[0:16]))
		x1 := archsimd.LoadUint8x16Array((*[16]uint8)(blk[16:32]))
		x2 := archsimd.LoadUint8x16Array((*[16]uint8)(blk[32:48]))
		x3 := archsimd.LoadUint8x16Array((*[16]uint8)(blk[48:64]))
		i0, i1, i2, i3 := x0.And(low4), x1.And(low4), x2.And(low4), x3.And(low4)
		y0, y1, y2, y3 := x0.Or(bit5), x1.Or(bit5), x2.Or(bit5), x3.Or(bit5)

		q := fold(w, x0.Equal(quote), x1.Equal(quote), x2.Equal(quote), x3.Equal(quote))
		bs := fold(w, x0.Equal(backslash), x1.Equal(backslash), x2.Equal(backslash), x3.Equal(backslash))
		sp := fold(w, spaceT.LookupOrZero(i0).Equal(x0), spaceT.LookupOrZero(i1).Equal(x1),
			spaceT.LookupOrZero(i2).Equal(x2), spaceT.LookupOrZero(i3).Equal(x3))
		op := fold(w, opT.LookupOrZero(i0).Equal(y0), opT.LookupOrZero(i1).Equal(y1),
			opT.LookupOrZero(i2).Equal(y2), opT.LookupOrZero(i3).Equal(y3))
		// b < 0x20 reuses bit5, which leaves one vector register free;
		// with a separate 0x1F constant, the loop reloaded a spilled one.
		ctl := fold(w, x0.Less(bit5), x1.Less(bit5), x2.Less(bit5), x3.Less(bit5))
		high := fold(w, x0.GreaterEqual(highMin), x1.GreaterEqual(highMin),
			x2.GreaterEqual(highMin), x3.GreaterEqual(highMin))

		// Store each pair of masks with one vector store, rather than
		// moving both lanes to general registers first.
		m := &out[b]
		store2(&m.Quote, q, bs)
		store2(&m.Space, sp, op)
		store2(&m.Ctl, ctl, high)
	}
}

// fold weights four lane masks by bitWeights and sums them with two
// pairwise adds (32-bit, then 16-bit lanes). Lane k of the result holds
// the movemask of input bytes 8k..8k+7: even bytes' bits in its low byte,
// odd bytes' in its high byte. The weights are disjoint, so no sum carries.
func fold(w archsimd.Uint8x16, a, b, c, d archsimd.Mask8x16) archsimd.Uint16x8 {
	ab := weigh(a, w).ConcatAddPairs(weigh(b, w))
	cd := weigh(c, w).ConcatAddPairs(weigh(d, w))
	return ab.ReshapeToUint16s().ConcatAddPairs(cd.ReshapeToUint16s())
}

func weigh(m archsimd.Mask8x16, w archsimd.Uint8x16) archsimd.Uint32x4 {
	return m.ToInt8x16().ToBits().And(w).ReshapeToUint32s()
}

// store2 ORs the two bytes of every lane of x and y (UZP1, UZP2, ORR) and
// stores the two resulting 64-bit masks at p and the field after it.
func store2(p *uint64, x, y archsimd.Uint16x8) {
	xb, yb := x.ReshapeToUint8s(), y.ReshapeToUint8s()
	xb.ConcatEven(yb).Or(xb.ConcatOdd(yb)).ReshapeToUint64s().StoreArray(pair(p))
}
