//go:build goexperiment.simd && amd64

package scan

import "simd/archsimd"

func archKernel() (Kernel, bool) {
	if archsimd.X86.AVX2() {
		return Kernel{"avx2", classifyAVX2}, true
	}
	return Kernel{}, false
}

// Nibble lookup tables for VPSHUFB, one copy per 128-bit lane. Entry i holds
// the only class member whose low nibble is i, or 0xFF (which never matches,
// because any byte >= 0x80 looks up 0).
var (
	spaceLUT = lut(map[byte]byte{0x0: ' ', 0x9: '\t', 0xA: '\n', 0xD: '\r'})
	opLUT    = lut(map[byte]byte{0xC: ',', 0xA: ':', 0xB: '{', 0xD: '}'}) // indexed by b|0x20
)

func lut(entries map[byte]byte) [32]uint8 {
	var t [32]uint8
	for i := range t {
		t[i] = 0xFF
	}
	for lo, c := range entries {
		t[lo], t[lo+16] = c, c
	}
	return t
}

// classifyAVX2 classifies two 32-byte halves per block with AVX2.
func classifyAVX2(data []byte, out []Masks) {
	data = data[:len(out)*BlockSize]
	spaceT := archsimd.LoadUint8x32Array(&spaceLUT)
	opT := archsimd.LoadUint8x32Array(&opLUT)
	quote := archsimd.BroadcastUint8x32('"')
	backslash := archsimd.BroadcastUint8x32('\\')
	bit5 := archsimd.BroadcastUint8x32(0x20)
	var zero archsimd.Int8x32

	for b := range out {
		blk := (*[BlockSize]byte)(data)
		data = data[BlockSize:]
		lo := archsimd.LoadUint8x32Array((*[32]uint8)(blk[:32]))
		hi := archsimd.LoadUint8x32Array((*[32]uint8)(blk[32:]))
		slo, shi := lo.BitsToInt8(), hi.BitsToInt8()
		ylo, yhi := lo.Or(bit5), hi.Or(bit5)
		// Store field by field: a composite literal is copied with legacy-SSE
		// MOVUPS, which stalls while the YMM upper halves are dirty.
		m := &out[b]
		m.Quote = join(lo.Equal(quote), hi.Equal(quote))
		m.Backslash = join(lo.Equal(backslash), hi.Equal(backslash))
		m.Space = join(spaceT.PermuteOrZeroGrouped(slo).Equal(lo),
			spaceT.PermuteOrZeroGrouped(shi).Equal(hi))
		m.Op = join(opT.PermuteOrZeroGrouped(ylo.BitsToInt8()).Equal(ylo),
			opT.PermuteOrZeroGrouped(yhi.BitsToInt8()).Equal(yhi))
		high := join(zero.Greater(slo), zero.Greater(shi))
		// Signed 0x20 > b holds for b < 0x20 and for b >= 0x80.
		m.Ctl = join(bit5.BitsToInt8().Greater(slo), bit5.BitsToInt8().Greater(shi)) &^ high
		m.High = high
	}
	// Leave the upper YMM halves clean: Go's own code uses legacy SSE
	// encodings, which pay a transition penalty on dirty state.
	archsimd.ClearAVXUpperBits()
}

func join(lo, hi archsimd.Mask8x32) uint64 {
	return uint64(lo.ToBits()) | uint64(hi.ToBits())<<32
}
