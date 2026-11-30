package jsonfmt

import (
	"bytes"
	"encoding/json"
	"fmt"
	"math/rand/v2"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"

	"github.com/paulourio/go-jsonfmt/internal/scan"
)

// compareSize is the size every comparison document is grown to.
const compareSize = 1 << 20

// shapes generates the comparison documents. Each generator appends one
// member or element; growDoc repeats it until the document reaches
// compareSize.
var shapes = []struct {
	name string
	open string
	gen  func(r *rand.Rand, b *strings.Builder, i int)
}{
	// One object of key: scalar members (strings, ints, floats, bools, null).
	{"flat", "{}", func(r *rand.Rand, b *strings.Builder, i int) {
		fmt.Fprintf(b, `"field_%06d":%s`, i, scalarValue(r, "ascii"))
	}},
	// One object of key: [scalars], each array 1-24 values of one type.
	{"keyarrays", "{}", func(r *rand.Rand, b *strings.Builder, i int) {
		fmt.Fprintf(b, `"series_%06d":[`, i)
		kind := []string{"int", "float", "ascii", "bool"}[r.IntN(4)]
		for j := range 1 + r.IntN(24) {
			if j > 0 {
				b.WriteByte(',')
			}
			b.WriteString(scalarValue(r, kind))
		}
		b.WriteByte(']')
	}},
	// Arrays of structs of arrays of structs of arrays of structs.
	{"structs", "[]", func(r *rand.Rand, b *strings.Builder, i int) {
		writeStruct(r, b, i, 3, 0, "word")
	}},
	// The same, with every struct carrying a "payload" string that holds a
	// JSON-encoded document of the same shape, recursively (payloads of
	// payloads are encoded twice, so escapes pile up).
	{"structs-embedded", "[]", func(r *rand.Rand, b *strings.Builder, i int) {
		writeStruct(r, b, i, 3, 2, "word")
	}},
	// The structs shape with non-ASCII text in every string: the slow path
	// for rune-width counting.
	{"structs-unicode", "[]", func(r *rand.Rand, b *strings.Builder, i int) {
		writeStruct(r, b, i, 3, 0, "unicode")
	}},
}

var asciiWords = []string{"alpha", "bravo", "charlie", "delta", "echo", "foxtrot", "golf", "hotel"}

var unicodeWords = []string{"naïve", "café", "日本語", "Ελληνικά", "русский", "emoji😀", "ünïcödé", "ação"}

// scalarValue returns a random scalar of the given kind. "ascii" is a word
// most of the time and sometimes another scalar; "word" and "unicode" are
// always strings.
func scalarValue(r *rand.Rand, kind string) string {
	if kind == "ascii" && r.IntN(5) == 0 {
		kind = []string{"int", "float", "bool", "null"}[r.IntN(4)]
	}
	switch kind {
	case "int":
		return strconv.Itoa(r.IntN(2_000_000) - 1_000_000)
	case "float":
		return fmt.Sprintf("%.*f", r.IntN(6), r.NormFloat64()*1e4)
	case "bool":
		return strconv.FormatBool(r.IntN(2) == 0)
	case "null":
		return "null"
	case "unicode":
		return `"` + unicodeWords[r.IntN(len(unicodeWords))] + " " + unicodeWords[r.IntN(len(unicodeWords))] + `"`
	default: // "ascii", "word"
		return `"` + asciiWords[r.IntN(len(asciiWords))] + "_" + strconv.Itoa(r.IntN(1000)) + `"`
	}
}

// writeStruct writes {"id","name","score","active",["payload"],"items"}
// where items is an array of structs one level down.
func writeStruct(r *rand.Rand, b *strings.Builder, id, depth, payload int, text string) {
	fmt.Fprintf(b, `{"id":%d,"name":%s,"score":%s,"active":%t`,
		id, scalarValue(r, text), scalarValue(r, "float"), r.IntN(2) == 0)
	// text is "word" or "unicode": names stay strings, so the shape has a
	// fixed Go type (see node in compare_v2_test.go).
	if payload > 0 {
		var inner strings.Builder
		writeStruct(r, &inner, id, 2, payload-1, text)
		enc, err := json.Marshal(inner.String())
		if err != nil {
			panic(err)
		}
		b.WriteString(`,"payload":`)
		b.Write(enc)
	}
	if depth > 1 {
		b.WriteString(`,"items":[`)
		for j := range 1 + r.IntN(4) {
			if j > 0 {
				b.WriteByte(',')
			}
			writeStruct(r, b, id*10+j, depth-1, payload, text)
		}
		b.WriteByte(']')
	}
	b.WriteByte('}')
}

func growDoc(seed uint64, open string, gen func(*rand.Rand, *strings.Builder, int)) []byte {
	r := rand.New(rand.NewPCG(seed, 0x6a736f6e))
	var b strings.Builder
	b.Grow(compareSize + 64<<10)
	b.WriteByte(open[0])
	for i := 0; b.Len() < compareSize; i++ {
		if i > 0 {
			b.WriteByte(',')
		}
		gen(r, &b, i)
	}
	b.WriteByte(open[1])
	return []byte(b.String())
}

// compareDocs returns the comparison documents, each minified and indented
// with two spaces (the indented copy is larger than compareSize).
var compareDocs = sync.OnceValue(func() map[string][]byte {
	docs := map[string][]byte{}
	for i, s := range shapes {
		minified := growDoc(uint64(i+1), s.open, s.gen)
		var indented bytes.Buffer
		if err := json.Indent(&indented, minified, "", "  "); err != nil {
			panic(fmt.Sprintf("%s: %v", s.name, err))
		}
		docs[s.name+"-min"] = minified
		docs[s.name+"-indented"] = indented.Bytes()
	}
	return docs
})

func compareDocNames() []string {
	var names []string
	for _, s := range shapes {
		names = append(names, s.name+"-min", s.name+"-indented")
	}
	return names
}

// formatter is one implementation under comparison.
//
// prepare runs once per document, outside the timer, and returns the
// operation to time: it appends the formatted output for that document to
// dst. Byte reformatters ignore prepare's cost; the marshal reference
// decodes the document there and times only the encoding.
type formatter struct {
	name    string
	prepare func(src []byte) (run func(dst []byte) ([]byte, error), err error)
}

// reformatter adapts a bytes-to-bytes formatter.
func reformatter(name string, fn func(dst, src []byte) ([]byte, error)) formatter {
	return formatter{name, func(src []byte) (func([]byte) ([]byte, error), error) {
		return func(dst []byte) ([]byte, error) { return fn(dst, src) }, nil
	}}
}

// The comparison runs as two binaries, because the jsonv2 experiment, on by
// default since Go 1.27, reimplements encoding/json on the v2 engine:
//
//   - GOEXPERIMENT=nojsonv2 (compare_v1_test.go): the classic v1 json.Indent
//     and jsonfmt with every kernel;
//   - default, jsonv2 on (compare_v2_test.go): encoding/json/v2, v1's Indent
//     as reimplemented on v2 (what Go 1.27 programs get), and jsonfmt's SIMD
//     build as a control that must match the first binary.
//
// Each file sets baselines and ourKernels, naming what actually runs.

// kernelChoice names one of our formatters and the stage-1 kernel it uses.
type kernelChoice struct{ name, kernel string }

// indentV1 is json.Indent with four-space indentation. Which engine runs
// it depends on the build, so each build file names it.
func indentV1(dst, src []byte) ([]byte, error) {
	buf := bytes.NewBuffer(dst)
	err := json.Indent(buf, src, "", "    ")
	return buf.Bytes(), err
}

// ours returns jsonfmt with each kernel in ourKernels this CPU supports.
func ours(tb testing.TB) []formatter {
	var fs []formatter
	for _, k := range ourKernels {
		if !slices.Contains(kernels(), k.kernel) {
			continue
		}
		f, err := newFormatter(DefaultOptions(), k.kernel)
		if err != nil {
			tb.Fatal(err)
		}
		fs = append(fs, reformatter(k.name, f.Append))
	}
	return fs
}

// TestCompareCorpus checks the comparison documents: that every kernel this
// CPU has formats them identically and to contract, and that each of our
// benchmark rows produces that same output, so the benchmark compares equal
// work. It does not depend on which rows a build benchmarks (ourKernels).
func TestCompareCorpus(t *testing.T) {
	for _, name := range compareDocNames() {
		src := compareDocs()[name]
		if !json.Valid(src) || len(src) < compareSize {
			t.Fatalf("%s: valid=%v size=%d", name, json.Valid(src), len(src))
		}
		want := checkFormatted(t, src, DefaultOptions())
		for _, k := range kernels() {
			f, err := newFormatter(DefaultOptions(), k)
			if err != nil {
				t.Fatal(err)
			}
			if out, err := f.Append(nil, src); err != nil || !bytes.Equal(out, want) {
				t.Fatalf("%s: kernel %s output differs (err %v)", name, k, err)
			}
		}
		for _, f := range ours(t) {
			if out, err := runOnce(f, src); err != nil || !bytes.Equal(out, want) {
				t.Fatalf("%s: benchmark row %s output differs (err %v)", name, f.name, err)
			}
		}
		for _, f := range baselines {
			if _, err := runOnce(f, src); err != nil {
				t.Fatalf("%s/%s: %v", name, f.name, err)
			}
		}
	}
}

func runOnce(f formatter, src []byte) ([]byte, error) {
	run, err := f.prepare(src)
	if err != nil {
		return nil, err
	}
	return run(nil)
}

// BenchmarkCompare formats each document with every implementation. Names
// are doc=<shape>/impl=<name>, for `benchstat -row /doc -col /impl`.
func BenchmarkCompare(b *testing.B) {
	impls := slices.Concat(baselines, ours(b))
	for _, name := range compareDocNames() {
		src := compareDocs()[name]
		for _, f := range impls {
			b.Run("doc="+name+"/impl="+f.name, func(b *testing.B) {
				run, err := f.prepare(src)
				if err != nil {
					b.Fatal(err)
				}
				out, err := run(nil)
				if err != nil {
					b.Fatal(err)
				}
				// Throughput counts input bytes for every column, including
				// the marshal reference, so the columns stay comparable.
				b.SetBytes(int64(len(src)))
				b.ReportAllocs()
				for b.Loop() {
					out, _ = run(out[:0])
				}
				b.ReportMetric(float64(len(out))/float64(len(src)), "out/in")
			})
		}
	}
}

// BenchmarkCompareStage1 isolates the scanner per kernel on the same
// documents: the hot kernel next to the end-to-end numbers. Kernel names
// follow the end-to-end columns (scalar, swar, simd).
func BenchmarkCompareStage1(b *testing.B) {
	for _, name := range compareDocNames() {
		src := compareDocs()[name]
		for _, k := range scan.Kernels() {
			impl := k.Name
			if impl == "avx2" || impl == "neon" {
				impl = "simd"
			}
			b.Run("doc="+name+"/impl="+impl, func(b *testing.B) {
				var s scan.Scanner
				b.SetBytes(int64(len(src)))
				for b.Loop() {
					s.Reset(src, k)
					for !s.Done() {
						s.Next()
					}
				}
			})
		}
	}
}
