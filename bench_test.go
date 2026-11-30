package jsonfmt

import (
	"bytes"
	"encoding/json"
	"fmt"
	"math/rand/v2"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/paulourio/go-jsonfmt/internal/scan"
)

// benchSize is the approximate size of each synthetic document.
const benchSize = 4 << 20

// corpus returns the benchmark documents by name: synthetic documents that
// stress different layouts and scanner paths, each minified and indented,
// plus any files in testdata/corpus (see `make corpus`).
var corpus = sync.OnceValue(func() map[string][]byte {
	docs := map[string][]byte{}
	for name, gen := range map[string]func(*rand.Rand, *strings.Builder){
		"records": genRecord, // arrays of similar objects: tables
		"numbers": genNumbers,
		"text":    genText, // long strings with escapes and non-ASCII
		"nested":  genNested,
	} {
		r := rand.New(rand.NewPCG(42, uint64(len(name))))
		minified, indented := growDoc(r, benchSize, "[]", func(r *rand.Rand, b *strings.Builder, _ int) { gen(r, b) })
		docs[name+"/min"] = minified
		docs[name+"/indented"] = indented
	}
	files, _ := filepath.Glob(filepath.Join("testdata", "corpus", "*.json"))
	for _, f := range files {
		if data, err := os.ReadFile(f); err == nil {
			docs["file/"+strings.TrimSuffix(filepath.Base(f), ".json")] = data
		}
	}
	return docs
})

func genRecord(r *rand.Rand, b *strings.Builder) {
	fmt.Fprintf(b, `{"id":%d,"user":"user%d","active":%t,"score":%.2f,"tags":["t%d","t%d"],"geo":{"lat":%.4f,"lon":%.4f}}`,
		r.IntN(1e6), r.IntN(1e4), r.IntN(2) == 0, r.Float64()*100, r.IntN(9), r.IntN(9),
		r.Float64()*180-90, r.Float64()*360-180)
}

func genNumbers(r *rand.Rand, b *strings.Builder) {
	b.WriteByte('[')
	for i := range 64 {
		if i > 0 {
			b.WriteByte(',')
		}
		fmt.Fprintf(b, "%.6g", r.NormFloat64()*1e3)
	}
	b.WriteByte(']')
}

var words = []string{"lorem", "ipsum", `quo\"te`, "tab\\t", "naïve", "日本", "emoji \\ud83d\\ude00", "back\\\\slash", "ünïcödé"}

func genText(r *rand.Rand, b *strings.Builder) {
	b.WriteString(`{"title":"`)
	for i := range 5 + r.IntN(40) {
		if i > 0 {
			b.WriteByte(' ')
		}
		b.WriteString(words[r.IntN(len(words))])
	}
	fmt.Fprintf(b, `","n":%d}`, r.IntN(100))
}

func genNested(r *rand.Rand, b *strings.Builder) {
	var rec func(depth int)
	rec = func(depth int) {
		if depth == 0 {
			fmt.Fprintf(b, `%d`, r.IntN(1000))
			return
		}
		b.WriteByte('{')
		for i := range 1 + r.IntN(4) {
			if i > 0 {
				b.WriteByte(',')
			}
			fmt.Fprintf(b, `"key_%d":`, i)
			rec(depth - 1)
		}
		b.WriteByte('}')
	}
	rec(2 + r.IntN(5))
}

func corpusNames() []string {
	names := make([]string, 0, len(corpus()))
	for name := range corpus() {
		names = append(names, name)
	}
	slices.Sort(names)
	return names
}

// BenchmarkFormat measures the whole pipeline with a reused Formatter.
func BenchmarkFormat(b *testing.B) {
	f, err := NewFormatter(DefaultOptions())
	if err != nil {
		b.Fatal(err)
	}
	for _, name := range corpusNames() {
		src := corpus()[name]
		b.Run(name, func(b *testing.B) {
			var out []byte
			b.SetBytes(int64(len(src)))
			b.ReportAllocs()
			for b.Loop() {
				if out, err = f.Append(out[:0], src); err != nil {
					b.Fatal(err)
				}
			}
			b.ReportMetric(float64(len(out))/float64(len(src)), "out/in")
		})
	}
}

// BenchmarkFormatOneShot measures Format, which starts every document with
// empty buffers, unlike a reused Formatter.
func BenchmarkFormatOneShot(b *testing.B) {
	for _, name := range corpusNames() {
		src := corpus()[name]
		b.Run(name, func(b *testing.B) {
			b.SetBytes(int64(len(src)))
			b.ReportAllocs()
			for b.Loop() {
				if _, err := Format(src, DefaultOptions()); err != nil {
					b.Fatal(err)
				}
			}
		})
	}
}

// BenchmarkStage1 measures the scanner alone, per kernel.
func BenchmarkStage1(b *testing.B) {
	for _, k := range scan.Kernels() {
		for _, name := range corpusNames() {
			b.Run(k.Name+"/"+name, func(b *testing.B) { benchStage1(b, corpus()[name], k) })
		}
	}
}

// benchStage1 times scanning src with kernel k.
func benchStage1(b *testing.B, src []byte, k scan.Kernel) {
	var s scan.Scanner
	b.SetBytes(int64(len(src)))
	for b.Loop() {
		s.Reset(src, k)
		for !s.Done() {
			s.Next()
		}
	}
}

// BenchmarkClassify measures each kernel on a cache-resident chunk.
func BenchmarkClassify(b *testing.B) {
	src := corpus()["text/min"][:scan.ChunkSize]
	out := make([]scan.Masks, len(src)/scan.BlockSize)
	for _, k := range scan.Kernels() {
		b.Run(k.Name, func(b *testing.B) {
			b.SetBytes(int64(len(src)))
			for b.Loop() {
				k.Classify(src, out)
			}
		})
	}
}

// BenchmarkStdlibIndent is a baseline: encoding/json.Indent re-indents
// without any layout decisions.
func BenchmarkStdlibIndent(b *testing.B) {
	for _, name := range corpusNames() {
		src := corpus()[name]
		b.Run(name, func(b *testing.B) {
			var out bytes.Buffer
			b.SetBytes(int64(len(src)))
			b.ReportAllocs()
			for b.Loop() {
				out.Reset()
				if err := json.Indent(&out, src, "", "    "); err != nil {
					b.Fatal(err)
				}
			}
		})
	}
}

// BenchmarkStdlibCompact is a baseline for the cheapest whitespace rewrite.
func BenchmarkStdlibCompact(b *testing.B) {
	for _, name := range corpusNames() {
		src := corpus()[name]
		b.Run(name, func(b *testing.B) {
			var out bytes.Buffer
			b.SetBytes(int64(len(src)))
			for b.Loop() {
				out.Reset()
				if err := json.Compact(&out, src); err != nil {
					b.Fatal(err)
				}
			}
		})
	}
}
