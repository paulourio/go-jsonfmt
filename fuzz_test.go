package jsonfmt

import (
	"encoding/json"
	"errors"
	"math/rand/v2"
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/paulourio/go-jsonfmt/internal/scan"
)

// fuzzSeeds are small documents in every shape the layouts care about.
func fuzzSeeds() []string {
	seeds := []string{
		`{"a":[1,2,{"b":null}],"c":"d"}`, `[1.5,2,3e4,-0,0.000]`, `[{"x":1},{"x":2,"y":3}]`,
		`"\u00e9\ud83d\ude00\/"`, `[[1,0],[0,1]]`, `{"alice":{"age":30},"bob":{"age":4,"admin":true}}`,
		`[{"a":1,"b":2},{"b":3,"a":4}]`, `[[[[[[[[1]]]]]]]]`, `{"":{"":[]}}`, `[`, `[1,]`, `{"a" 1}`,
		"\"a\x01\"", `"\x"`, `01`, `tru`, "\ufeff{}", "\"\xff\"",
	}
	// Reproductions of defects found by review, which the fuzzers had missed:
	// stray UTF-8 continuation bytes (widths), and one long element in a
	// packed array (compact layout).
	stray := `"` + strings.Repeat("\x80", 50) + `"`
	seeds = append(seeds, "["+strings.Repeat(stray+",", 9)+stray+"]",
		"["+strings.Repeat("1,", 60)+"["+strings.TrimSuffix(strings.Repeat("1234,", 200), ",")+"]]")
	r := rand.New(rand.NewPCG(1, 1))
	for _, s := range shapes {
		var b strings.Builder
		b.WriteByte(s.open[0])
		for i := range 3 {
			if i > 0 {
				b.WriteByte(',')
			}
			s.gen(r, &b, i)
		}
		b.WriteByte(s.open[1])
		seeds = append(seeds, b.String())
	}
	return seeds
}

// optionsFrom maps fuzzer bytes onto in-range options, covering widths
// below, near, and above typical line lengths.
func optionsFrom(width uint16, indent, inline, compact, minItems, table, pad uint8) Options {
	return Options{
		Width:                     int(width) % 300,
		Indent:                    int(indent) % 9,
		MaxInlineComplexity:       int(inline) % 5,
		MaxCompactArrayComplexity: int(compact) % 5,
		MinCompactArrayRowItems:   int(minItems) % 6,
		MaxTableRowComplexity:     int(table) % 5,
		MaxKeyPadding:             int(pad) % 24,
		SplitArrayElementItems:    int(width>>9) % 4,
	}
}

// FuzzFormatOptions checks the formatter's contract under random options:
// valid output, whitespace-only change, idempotence, no trailing spaces, and
// no line wider than Width holding two siblings. With straddle set, the
// document is shifted across a scanner chunk boundary.
func FuzzFormatOptions(f *testing.F) {
	for i, s := range fuzzSeeds() {
		f.Add([]byte(s), uint16(20+i*13), uint8(i), uint8(i), uint8(i+1), uint8(i), uint8(i+2), uint8(i*3), i%3 == 0)
		f.Add([]byte(s), uint16((i%3+1)<<9+(20+i*13)), uint8(i), uint8(3), uint8(3), uint8(2), uint8(3), uint8(i*3), false)
	}
	f.Fuzz(func(t *testing.T, src []byte, width uint16, indent, inline, compact, minItems, table, pad uint8,
		straddle bool,
	) {
		opt := optionsFrom(width, indent, inline, compact, minItems, table, pad)
		if straddle {
			// Push the document across the scanner's 32 KiB chunk boundary,
			// where stage 2 must refill (and may meet empty chunks).
			src = append([]byte(strings.Repeat(" ", scan.ChunkSize-int(width)%(len(src)+1))), src...)
		}
		_, err := Format(src, opt)
		if valid := json.Valid(src); valid != (err == nil) {
			t.Fatalf("err = %v, json.Valid = %v", err, valid)
		}
		if err == nil {
			checkFormatted(t, src, opt)
		}
	})
}

// FuzzSyntaxError checks every rejection: it is a *SyntaxError (never
// ErrInternal) whose line and column agree with its offset.
func FuzzSyntaxError(f *testing.F) {
	for _, s := range fuzzSeeds() {
		f.Add([]byte(s))
	}
	f.Fuzz(func(t *testing.T, src []byte) {
		_, err := Format(src, DefaultOptions())
		if err == nil {
			return
		}
		if errors.Is(err, ErrInternal) {
			t.Fatalf("validators disagree on %q: %v", src, err)
		}
		var se *SyntaxError
		if !errors.As(err, &se) {
			t.Fatalf("error %v (%T) is not a *SyntaxError", err, err)
		}
		if se.Offset < 0 || se.Offset > len(src) {
			t.Fatalf("offset %d outside input of %d bytes", se.Offset, len(src))
		}
		before := src[:se.Offset]
		line := 1 + strings.Count(string(before), "\n")
		lastNL := strings.LastIndexByte(string(before), '\n')
		col := utf8.RuneCount(before[lastNL+1:]) + 1
		if se.Line != line || se.Column != col || se.Msg == "" {
			t.Fatalf("error %q at offset %d: want line %d column %d", se, se.Offset, line, col)
		}
	})
}
