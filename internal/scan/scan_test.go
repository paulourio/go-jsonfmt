package scan

import (
	"bytes"
	"math/rand/v2"
	"slices"
	"strings"
	"testing"
)

// refMasks classifies one block a byte at a time.
func refMasks(blk []byte) Masks {
	var m Masks
	for i, c := range blk {
		bit := uint64(1) << i
		y := c | 0x20
		switch c {
		case '"':
			m.Quote |= bit
		case '\\':
			m.Backslash |= bit
		case ' ', '\t', '\n', '\r':
			m.Space |= bit
		}
		if y == ',' || y == ':' || y == '{' || y == '}' {
			m.Op |= bit
		}
		if c < 0x20 {
			m.Ctl |= bit
		}
		if c >= 0x80 {
			m.High |= bit
		}
	}
	return m
}

// refStructural walks src a byte at a time and returns the offsets the
// scanner must emit, plus whether it saw a string-level error.
func refStructural(src []byte) (idx []uint32, bad bool) {
	inStr, esc, inScalar := false, false, false
	for i, c := range src {
		escaped := esc
		esc = c == '\\' && !escaped
		if inStr {
			switch {
			case escaped:
				if !validEscape(src, i) {
					bad = true
				}
			case c == '"':
				inStr = false
				idx = append(idx, uint32(i))
			case c < 0x20:
				bad = true
			}
			continue
		}
		switch {
		case c == '"' && !escaped:
			inStr, inScalar = true, false
			idx = append(idx, uint32(i))
		case c|0x20 == ',' || c|0x20 == ':' || c|0x20 == '{' || c|0x20 == '}':
			inScalar = false
			idx = append(idx, uint32(i))
		case c == ' ' || c == '\t' || c == '\n' || c == '\r':
			inScalar = false
		default:
			// Includes an escaped quote outside a string: the bit-parallel
			// scanner resolves escapes before string spans, so a backslash
			// escapes the next byte everywhere. Such input is invalid anyway
			// because the backslash itself starts a bad scalar.
			if !inScalar {
				idx = append(idx, uint32(i))
			}
			inScalar = true
		}
	}
	return append(idx, uint32(len(src))), bad || inStr
}

func validEscape(src []byte, i int) bool {
	switch src[i] {
	case '"', '\\', '/', 'b', 'f', 'n', 'r', 't':
		return true
	case 'u':
		return i+4 < len(src) && isHex(src[i+1]) && isHex(src[i+2]) && isHex(src[i+3]) && isHex(src[i+4])
	}
	return false
}

// alphabet biases random input toward bytes that matter to the scanner.
var alphabet = []byte("\"\"\"\\\\ \t\n\r,:{}[]01e.-+tfnu\x00\x0c\x1a\x1f\x7f\x80\xc3\xa9\xffaz/AF")

func randomInput(r *rand.Rand, n int) []byte {
	b := make([]byte, n)
	for i := range b {
		if r.IntN(8) == 0 {
			b[i] = byte(r.Uint32())
		} else {
			b[i] = alphabet[r.IntN(len(alphabet))]
		}
	}
	return b
}

func TestKernelsMatchReference(t *testing.T) {
	r := rand.New(rand.NewPCG(1, 2))
	for _, k := range Kernels() {
		t.Run(k.Name, func(t *testing.T) {
			for range 2000 {
				data := randomInput(r, BlockSize*(1+r.IntN(4)))
				got := make([]Masks, len(data)/BlockSize)
				k.Classify(data, got)
				for b := range got {
					if want := refMasks(data[b*BlockSize : (b+1)*BlockSize]); got[b] != want {
						t.Fatalf("block %d of %q:\n got %+v\nwant %+v", b, data, got[b], want)
					}
				}
			}
		})
	}
}

func scanAll(s *Scanner, src []byte, k Kernel) []uint32 {
	s.Reset(src, k)
	var all []uint32
	for !s.Done() {
		all = append(all, s.Next()...)
	}
	return all
}

func TestStructuralMatchesReference(t *testing.T) {
	r := rand.New(rand.NewPCG(3, 4))
	sizes := []int{0, 1, 63, 64, 65, 127, 128, 200, ChunkSize - 1, ChunkSize, ChunkSize + 70}
	for _, k := range Kernels() {
		t.Run(k.Name, func(t *testing.T) {
			var s Scanner
			for i := range 3000 {
				n := r.IntN(300)
				if i < len(sizes) {
					n = sizes[i]
				}
				src := randomInput(r, n)
				want, wantBad := refStructural(src)
				got := scanAll(&s, src, k)
				if !slices.Equal(got, want) {
					t.Fatalf("kernel %s, input %q:\n got %v\nwant %v", k.Name, trunc(src), got, want)
				}
				if gotBad := s.ErrOffset >= 0; gotBad != wantBad {
					t.Fatalf("input %q: error = %v (offset %d), want %v", trunc(src), gotBad, s.ErrOffset, wantBad)
				}
			}
		})
	}
}

// TestEscapes checks every byte after a backslash, and every byte in each
// digit position of \u, against the reference: random input almost always
// fails for some other reason first, which hides a wrong escape verdict.
// Each string starts a block and also straddles a block boundary.
func TestEscapes(t *testing.T) {
	var cases [][]byte
	for c := range 256 {
		cases = append(cases, []byte{'"', '\\', byte(c), '"'})
		for d := range 4 {
			u := []byte(`"\u0aF9"`)
			u[3+d] = byte(c)
			cases = append(cases, u)
		}
	}
	for _, k := range Kernels() {
		var s Scanner
		for _, c := range cases {
			for _, pad := range []int{0, BlockSize - 3} {
				src := append(bytes.Repeat([]byte(" "), pad), c...)
				_, wantBad := refStructural(src)
				scanAll(&s, src, k)
				if gotBad := s.ErrOffset >= 0; gotBad != wantBad {
					t.Errorf("kernel %s, input %q: error = %v, want %v", k.Name, src, gotBad, wantBad)
				}
			}
		}
	}
}

func TestNonASCII(t *testing.T) {
	src := make([]byte, 300)
	for i := range src {
		src[i] = ' '
	}
	src[150] = 0xC3
	var s Scanner
	scanAll(&s, src, Best())
	if s.NonASCII != 128 {
		t.Fatalf("NonASCII = %d, want 128 (start of the block holding offset 150)", s.NonASCII)
	}
}

func trunc(b []byte) []byte {
	if len(b) > 400 {
		return b[:400]
	}
	return b
}

// TestKernelList checks the kernel registry: a fixed order with the
// portable kernels first, Best last, and Lookup by name.
func TestKernelList(t *testing.T) {
	ks := Kernels()
	if len(ks) < 2 || ks[0].Name != "scalar" || ks[1].Name != "swar" {
		t.Fatalf("kernels %v: want scalar, swar first", kernelNames(ks))
	}
	if Best().Name != ks[len(ks)-1].Name {
		t.Fatalf("Best() = %s, want %s", Best().Name, ks[len(ks)-1].Name)
	}
	for _, k := range ks {
		if got, ok := Lookup(k.Name); !ok || got.Name != k.Name {
			t.Errorf("Lookup(%q) = %q, %v", k.Name, got.Name, ok)
		}
	}
	if _, ok := Lookup("avx9000"); ok {
		t.Error("Lookup of an unknown kernel succeeded")
	}
}

func kernelNames(ks []Kernel) []string {
	names := make([]string, len(ks))
	for i, k := range ks {
		names[i] = k.Name
	}
	return names
}

func fuzzScanSeeds() []string {
	return []string{
		`{"a":[1,2,{"b":null}],"c":"d\"e\\"}`, `"\\\\\\\"x"`, "\"\x01\"", `"\u12g4"`, `[1 2]`,
		"\"\u00e9\\u00e9\"", `{"payload":"{\"a\":\"{\\\"b\\\":1}\"}"}`, strings.Repeat(`\`, 70) + `"`,
	}
}

// FuzzKernels compares every kernel's masks with the byte-at-a-time
// classifier on arbitrary blocks.
func FuzzKernels(f *testing.F) {
	for _, s := range fuzzScanSeeds() {
		f.Add([]byte(s))
	}
	f.Fuzz(func(t *testing.T, data []byte) {
		blocks := (len(data) + BlockSize - 1) / BlockSize
		buf := make([]byte, blocks*BlockSize)
		copy(buf, data)
		for _, k := range Kernels() {
			got := make([]Masks, blocks)
			k.Classify(buf, got)
			for b := range got {
				if want := refMasks(buf[b*BlockSize : (b+1)*BlockSize]); got[b] != want {
					t.Fatalf("kernel %s, block %d of %q:\n got %+v\nwant %+v", k.Name, b, buf, got[b], want)
				}
			}
		}
	})
}

// FuzzScanner compares structural offsets and error detection with the
// byte-at-a-time state machine, optionally shifting the input so that it
// straddles a chunk boundary (where carried state matters most).
func FuzzScanner(f *testing.F) {
	for i, s := range fuzzScanSeeds() {
		f.Add([]byte(s), uint8(i), i%2 == 0)
	}
	f.Fuzz(func(t *testing.T, data []byte, shift uint8, straddle bool) {
		src := data
		if straddle {
			pad := ChunkSize - int(shift)%(len(data)+1)
			src = append([]byte(strings.Repeat(" ", pad)), data...)
		}
		want, wantBad := refStructural(src)
		for _, k := range Kernels() {
			var s Scanner
			got := scanAll(&s, src, k)
			if !slices.Equal(got, want) {
				t.Fatalf("kernel %s, input %q:\n got %v\nwant %v", k.Name, trunc(src), got, want)
			}
			if gotBad := s.ErrOffset >= 0; gotBad != wantBad {
				t.Fatalf("kernel %s, input %q: error = %v, want %v", k.Name, trunc(src), gotBad, wantBad)
			}
		}
	})
}

func isHex(c byte) bool {
	return '0' <= c && c <= '9' || 'a' <= c && c <= 'f' || 'A' <= c && c <= 'F'
}
