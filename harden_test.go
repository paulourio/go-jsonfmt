package jsonfmt

import (
	"bytes"
	"errors"
	"fmt"
	"maps"
	"math"
	"math/rand/v2"
	"runtime"
	"strings"
	"testing"
	"unicode/utf8"
	"unsafe"

	"github.com/paulourio/go-jsonfmt/internal/scan"
)

// Each limit gets a test that crosses it and a control just under it, and
// each fixed defect a regression test.

func TestOptionBounds(t *testing.T) {
	fields := []struct {
		name string
		min  int
		max  int
		set  func(*Options, int)
	}{
		{"Width", 0, widthLimit, func(o *Options, v int) { o.Width = v }},
		{"Indent", 0, indentLimit, func(o *Options, v int) { o.Indent = v }},
		{"MaxInlineComplexity", 0, complexityLimit, func(o *Options, v int) { o.MaxInlineComplexity = v }},
		{"MaxCompactArrayComplexity", 0, complexityLimit, func(o *Options, v int) { o.MaxCompactArrayComplexity = v }},
		{"MinCompactArrayRowItems", 0, rowItemsLimit, func(o *Options, v int) { o.MinCompactArrayRowItems = v }},
		{"MaxTableRowComplexity", 0, complexityLimit, func(o *Options, v int) { o.MaxTableRowComplexity = v }},
		{"MaxKeyPadding", 0, widthLimit, func(o *Options, v int) { o.MaxKeyPadding = v }},
		{"SplitArrayElementItems", 0, rowItemsLimit, func(o *Options, v int) { o.SplitArrayElementItems = v }},
		{"MaxOutputRatio", -1, outputRatioLimit, func(o *Options, v int) { o.MaxOutputRatio = v }},
	}
	for _, f := range fields {
		for _, tc := range []struct {
			val int
			ok  bool
		}{{f.min, true}, {f.max, true}, {f.max + 1, false}, {f.min - 1, false}} {
			opt := DefaultOptions()
			f.set(&opt, tc.val)
			_, err := Format([]byte(`[1,{"a":[2]}]`), opt)
			if tc.ok != (err == nil) || (!tc.ok && !errors.Is(err, ErrInvalidOptions)) {
				t.Errorf("%s = %d: err = %v, want ok = %v", f.name, tc.val, err, tc.ok)
			}
			if want := fmt.Sprintf("want %d to %d", f.min, f.max); !tc.ok && !strings.Contains(err.Error(), want) {
				t.Errorf("%s = %d: err = %v, want it to name the range (%s)", f.name, tc.val, err, want)
			}
		}
	}
}

func TestKernelEnv(t *testing.T) {
	for _, name := range kernels() {
		t.Setenv(kernelEnv, name)
		f, err := NewFormatter(DefaultOptions())
		if err != nil {
			t.Fatalf("%s=%s: %v", kernelEnv, name, err)
		}
		if k := f.b.kernel.Name; k != name {
			t.Errorf("%s=%s: got kernel %s", kernelEnv, name, k)
		}
	}
	t.Setenv(kernelEnv, "avx9000")
	_, err := Format([]byte(`[1]`), DefaultOptions())
	if !errors.Is(err, ErrInvalidOptions) || !strings.Contains(err.Error(), "swar") {
		t.Fatalf("unknown kernel: err = %v, want ErrInvalidOptions listing the kernels", err)
	}
}

func TestNestingBound(t *testing.T) {
	deep := func(d int) []byte { return []byte(strings.Repeat("[", d) + strings.Repeat("]", d)) }
	if _, err := Format(deep(maxNesting), DefaultOptions()); err != nil {
		t.Fatalf("depth %d: %v", maxNesting, err)
	}
	var se *SyntaxError
	if _, err := Format(deep(maxNesting+1), DefaultOptions()); !errors.As(err, &se) {
		t.Fatalf("depth %d: err = %v, want a SyntaxError", maxNesting+1, err)
	}
}

func TestInputSizeBound(t *testing.T) {
	f, err := NewFormatter(DefaultOptions())
	if err != nil {
		t.Fatal(err)
	}
	f.maxInput = 8
	if _, err = f.Append(nil, []byte(`[1,2,3] `)); err != nil { // exactly 8 bytes
		t.Fatalf("at the bound: %v", err)
	}
	_, err = f.Append(nil, []byte(`[1,2,3]  `))
	if !errors.Is(err, ErrInputTooLarge) || !strings.Contains(err.Error(), "MaxInputSize (8)") {
		t.Fatalf("over the bound: err = %v, want ErrInputTooLarge naming the limit", err)
	}
}

// TestOutputBound lands exactly on the bound (MaxOutputRatio * len(src) +
// the slack) and one byte under it.
func TestOutputBound(t *testing.T) {
	src := []byte(`{"a":[1,2,3],"b":{"c":"long enough to need a few lines when the width is small"}}`)
	opt := DefaultOptions()
	opt.Width, opt.MaxOutputRatio = 20, -1
	want, err := Format(src, opt)
	if err != nil {
		t.Fatal(err)
	}
	prefix := []byte("prefix:")
	format := func(slack int) ([]byte, error) {
		o := opt
		o.MaxOutputRatio = 1
		f, ferr := NewFormatter(o)
		if ferr != nil {
			t.Fatal(ferr)
		}
		f.p.slack = slack
		return f.Append(bytes.Clone(prefix), src)
	}
	got, err := format(len(want) - len(src)) // bound = len(want)
	if err != nil || !bytes.Equal(got, append(bytes.Clone(prefix), want...)) {
		t.Fatalf("output exactly at the bound: %q, %v", got, err)
	}
	got, err = format(len(want) - len(src) - 1)
	if !errors.Is(err, ErrOutputTooLarge) || !bytes.Equal(got, prefix) ||
		!strings.Contains(err.Error(), "MaxOutputRatio 1") {
		t.Fatalf("one byte over: %q, %v; want dst unchanged and ErrOutputTooLarge naming the ratio", got, err)
	}
}

func TestOutputBoundSaturates(t *testing.T) {
	if got := satAdd(math.MaxInt-5, 10); got != math.MaxInt {
		t.Fatalf("satAdd near MaxInt = %d", got)
	}
	opt := DefaultOptions()
	opt.MaxOutputRatio = outputRatioLimit
	f, err := NewFormatter(opt)
	if err != nil {
		t.Fatal(err)
	}
	if out, err := f.Append([]byte("x"), []byte("1")); err != nil || string(out) != "x1\n" {
		t.Fatalf("largest ratio with non-empty dst: %q, %v", out, err)
	}
}

// TestIndentationCap checks that deep nesting stops adding indentation at
// half the width, so output grows linearly with depth.
func TestIndentationCap(t *testing.T) {
	opt := DefaultOptions()
	opt.Width, opt.Indent, opt.MaxInlineComplexity = 8, 2, 0
	got := checkFormatted(t, []byte(`[[[[1]]]]`), opt)
	// Width 8 / 2 / Indent 2 = 2 levels of indentation at most.
	want := "[\n  [\n    [\n    [\n    1\n    ]\n    ]\n  ]\n]\n"
	if string(got) != want {
		t.Fatalf("got:\n%s\nwant:\n%s", got, want)
	}

	src := []byte(strings.Repeat("[", maxNesting) + strings.Repeat("]", maxNesting))
	out, err := Format(src, DefaultOptions())
	if err != nil {
		t.Fatal(err)
	}
	// Every level costs two lines of at most Width/2 spaces plus a bracket.
	if bound := len(src) * (DefaultOptions().Width/2 + 2); len(out) > bound {
		t.Fatalf("depth %d: output %d bytes, want at most %d", maxNesting, len(out), bound)
	}
}

// TestRowIgnoresSaturatedCount plants a saturated member count on a table
// row: no input can reach one (such rows are wider than widthLimit), but the
// row writer must walk members by skip pointer and never trust the count.
func TestRowIgnoresSaturatedCount(t *testing.T) {
	src := []byte(`[[1,2,3,4],[5,6,7,8]]`)
	opt := DefaultOptions()
	opt.MaxInlineComplexity = 1 // the outer array is laid out as a table
	f, err := NewFormatter(opt)
	if err != nil {
		t.Fatal(err)
	}
	want, err := f.Append(nil, src)
	if err != nil {
		t.Fatal(err)
	}
	if !f.b.build(src) {
		t.Fatal("build failed")
	}
	row := &f.b.tape[1]
	row.info = row.info&0xFFF | satCount<<12
	got, err := f.p.print(nil, src, f.b.tape)
	if err != nil || !bytes.Equal(got, want) {
		t.Fatalf("with a saturated count:\n%s\nwant:\n%s (err %v)", got, want, err)
	}
}

func TestCommasInside(t *testing.T) {
	for _, tc := range []struct {
		line string
		want int
	}{
		{`    "key": "a, b",`, 0},
		{`    {"a": 1, "b": [2, 3]},`, 2},
		{`    1,  22,  333,`, 2},
		{`    "k\",": 1, "x": 2`, 1},
		{`    ],`, 0},
	} {
		if got := innerCommas([]byte(tc.line)); got != tc.want {
			t.Errorf("innerCommas(%q) = %d, want %d", tc.line, got, tc.want)
		}
	}
}

// TestInvalidUTF8Width is the regression test for widths that counted each
// stray continuation byte as zero runes: a line far wider than Width held
// many values.
func TestInvalidUTF8Width(t *testing.T) {
	s := `"` + strings.Repeat("\x80", 50) + `"`
	src := []byte("[" + strings.Repeat(s+",", 99) + s + "]")
	checkFormatted(t, src, DefaultOptions())
}

// TestCompactLongElement is the regression test for a compact layout that
// judged elements by their average width and wrote a long, breakable one on
// a single over-wide line.
func TestCompactLongElement(t *testing.T) {
	src := "[" + strings.Repeat("1,", 60) + "[" + strings.TrimSuffix(strings.Repeat("1234,", 200), ",") + "]]"
	checkFormatted(t, []byte(src), DefaultOptions())
}

// TestCompactExactWidth is the regression test for a packed compact array
// whose fit check forgot the comma: an element exactly as wide as its line
// was written with its comma one column past Width. At the defaults the
// elements' line holds 116 columns; the inner arrays are 115, 116, and 117
// wide (the last one does not fit and moves to the expanded layout).
func TestCompactExactWidth(t *testing.T) {
	for _, head := range []string{"1,11", "11,11", "111,11"} {
		inner := "[" + head + strings.Repeat(",1", 36) + "]"
		src := "[1," + inner + strings.Repeat(",2", 20) + "]"
		checkFormatted(t, []byte(src), DefaultOptions())
	}
}

func TestOverlappingBuffers(t *testing.T) {
	src := []byte(`{"key":[1,2,3],"other":{"a":"bbbb"}}`)
	want, err := Format(bytes.Clone(src), DefaultOptions())
	if err != nil {
		t.Fatal(err)
	}
	buf := make([]byte, len(src), 4096)
	copy(buf, src)
	f, err := NewFormatter(DefaultOptions())
	if err != nil {
		t.Fatal(err)
	}
	if got, aerr := f.Append(buf[:0], buf); aerr != nil || !bytes.Equal(got, want) {
		t.Fatalf("Append(buf[:0], buf) = %q, %v; want %q", got, aerr, want)
	}
	// src starts inside dst's spare capacity, so the output overwrites it.
	copy(buf, "abc")
	copy(buf[3:3+len(src)], src)
	got, err := f.Append(buf[:3], buf[3:3+len(src)])
	if err != nil || !bytes.Equal(got, append([]byte("abc"), want...)) {
		t.Fatalf("Append(buf[:3], buf[3:]) = %q, %v; want %q", got, err, "abc"+string(want))
	}
	// dst lies inside src: appending to it overwrites src's tail.
	copy(buf, src)
	got, err = f.Append(buf[:1], buf[:len(src)])
	if err != nil || !bytes.Equal(got, append(bytes.Clone(src[:1]), want...)) {
		t.Fatalf("Append(buf[:1], buf) = %q, %v; want %q", got, err, string(src[:1])+string(want))
	}
}

// TestDocumentedMemory holds the memory figure that MaxInputSize's comment
// and the jsonfmt -max-size flag's help state: about 16 bytes per JSON
// value, which is one tape entry.
func TestDocumentedMemory(t *testing.T) {
	if n := unsafe.Sizeof(tok{}); n != 16 {
		t.Errorf("a tape entry is %d bytes; update MaxInputSize's comment and cmd/jsonfmt's -max-size help, which say 16", n)
	}
}

// TestOneShotAllocation holds Format's buffer sizing: the tape is sized from
// stage 1's first chunk and the output from the root's inline width, so a
// call that starts from empty buffers allocates a small multiple of its
// input. Growing both by append's steps allocated 6.6 to 23.9 times the input
// on these documents.
func TestOneShotAllocation(t *testing.T) {
	if testing.Short() {
		t.Skip("generates 10 MiB of documents")
	}
	if raceEnabled {
		t.Skip("the race detector changes how the runtime allocates")
	}
	for _, d := range compareDocs() {
		var before, after runtime.MemStats
		runtime.ReadMemStats(&before)
		if _, err := Format(d.src, DefaultOptions()); err != nil {
			t.Fatal(err)
		}
		runtime.ReadMemStats(&after)
		if got := float64(after.TotalAlloc-before.TotalAlloc) / float64(len(d.src)); got > 7 {
			t.Errorf("%s: Format allocated %.1f times its input, want at most 7", d.name, got)
		}
	}
}

// TestAppendKeepsFittingBuffer holds that the output reservation never
// reallocates a dst with room for the output, including layouts that
// expand every container.
func TestAppendKeepsFittingBuffer(t *testing.T) {
	narrow := DefaultOptions()
	narrow.Width = 8
	docs := []string{`"s"`, `[1,2]`, `{"a":[1,2,3],"b":{"c":"日本語"}}`, `[[1],[2],{"k":[]}]`, `[]`}
	for _, opt := range []Options{DefaultOptions(), narrow} {
		f, err := NewFormatter(opt)
		if err != nil {
			t.Fatal(err)
		}
		srcs := [][]byte{}
		for _, d := range docs {
			srcs = append(srcs, []byte(d))
		}
		if !testing.Short() {
			for _, d := range compareDocs() {
				srcs = append(srcs, d.src)
			}
		}
		for _, src := range srcs {
			want, err := Format(src, opt)
			if err != nil {
				t.Fatal(err)
			}
			dst := make([]byte, 0, len(want))
			got, err := f.Append(dst, src)
			if err != nil || !bytes.Equal(got, want) {
				t.Fatalf("Append(%.40q) = %v, differs from Format", src, err)
			}
			if unsafe.SliceData(got) != unsafe.SliceData(dst) {
				t.Errorf("Width %d, %.40q: Append reallocated a dst with room for its %d-byte output", opt.Width, src, len(want))
			}
		}
	}
}

// TestKeptBuffers crosses the bound on buffers kept between documents: a
// tape (16 bytes a value) and a table's shapes (rows, cols, slots, starts,
// and the pool itself) just under the bound are kept for the next document,
// and ones over it are dropped.
func TestKeptBuffers(t *testing.T) {
	table := []byte(`[{"a":1,"b":2},{"a":3,"b":4},{"a":5,"b":6},{"a":7,"b":8}]`) // 13 values, 8 cells
	for _, tc := range []struct {
		keep int
		kept bool
	}{{4096, true}, {64, false}} {
		opt := DefaultOptions()
		opt.Width = 24 // too narrow for one line, so the array becomes a table
		f, err := NewFormatter(opt)
		if err != nil {
			t.Fatal(err)
		}
		f.keep = tc.keep
		if _, err = f.Append(nil, table); err != nil {
			t.Fatal(err)
		}
		tapeKept := cap(f.b.tape) > 0
		shapesKept := len(f.p.shapes) > 0 && cap(f.p.shapes[0].slots) > 0
		if tapeKept != tc.kept || shapesKept != tc.kept {
			t.Errorf("keep %d: tape kept %v, shapes kept %v; want %v", tc.keep, tapeKept, shapesKept, tc.kept)
		}
	}

	// Many nested columns grow p.shapes and sh.cols even when each nested
	// shape holds only one slot; releaseShapes must drop the pool past keep.
	var b strings.Builder
	b.WriteByte('[')
	for r := range 2 {
		if r > 0 {
			b.WriteByte(',')
		}
		b.WriteByte('{')
		for c := range 40 {
			if c > 0 {
				b.WriteByte(',')
			}
			fmt.Fprintf(&b, `"c%d":[%d]`, c, r)
		}
		b.WriteByte('}')
	}
	b.WriteByte(']')
	wide := DefaultOptions()
	wide.Width = 4096
	f, err := NewFormatter(wide)
	if err != nil {
		t.Fatal(err)
	}
	f.keep = 4096
	if _, err = f.Append(nil, []byte(b.String())); err != nil {
		t.Fatal(err)
	}
	if len(f.p.shapes) != 0 {
		t.Errorf("wide nested table retained %d shapes past keep=%d", len(f.p.shapes), f.keep)
	}
}

func TestFormatterReleasesInput(t *testing.T) {
	opt := DefaultOptions()
	opt.Width = 4096
	f, err := NewFormatter(opt)
	if err != nil {
		t.Fatal(err)
	}
	// Trigger sh.colIdx (> colIndexThreshold columns) so release must clear it.
	var b strings.Builder
	b.WriteString("[{")
	for i := range 40 {
		if i > 0 {
			b.WriteByte(',')
		}
		fmt.Fprintf(&b, `"k%d":1`, i)
	}
	b.WriteString("},{")
	for i := range 40 {
		if i > 0 {
			b.WriteByte(',')
		}
		fmt.Fprintf(&b, `"k%d":2`, i)
	}
	b.WriteString("}]")
	if _, err = f.Append(nil, []byte(b.String())); err != nil {
		t.Fatal(err)
	}
	if f.b.src != nil || f.p.src != nil || f.p.tape != nil || f.p.out != nil {
		t.Fatal("Formatter still references the last document")
	}
	for i, sh := range f.p.shapes {
		if len(sh.colIdx) != 0 {
			t.Fatalf("shape %d still retains %d colIdx entries referencing src", i, len(sh.colIdx))
		}
	}
}

// TestTableDistinctKeysLinear is the regression test for O(N^2) column
// accumulation in findColumn and nestColumns when rows carry distinct keys
// (both at default Width where minW aborts early, and at huge Width where
// findColumnIndexed keeps lookups O(1)).
func TestTableDistinctKeysLinear(t *testing.T) {
	build := func(n int, val string) []byte {
		var b strings.Builder
		b.WriteByte('[')
		for i := range n {
			if i > 0 {
				b.WriteByte(',')
			}
			fmt.Fprintf(&b, `{"k%d":%s}`, i, val)
		}
		b.WriteByte(']')
		return []byte(b.String())
	}
	checkFormatted(t, build(16000, "1"), DefaultOptions())
	checkFormatted(t, build(8000, "[1]"), DefaultOptions())

	// Huge Width keeps minW <= avail across thousands of distinct columns,
	// exercising findColumnIndexed and duplicate-key rejection.
	wide := DefaultOptions()
	wide.Width = widthLimit
	wide.MaxOutputRatio = -1
	if _, err := Format(build(2000, "1"), wide); err != nil {
		t.Fatalf("wide distinct keys: %v", err)
	}

	// Duplicate keys past colIndexThreshold must preserve member order and
	// reject out-of-order duplicates identically to the linear scan.
	var dup strings.Builder
	dup.WriteString("[{")
	for i := range 40 {
		if i > 0 {
			dup.WriteByte(',')
		}
		fmt.Fprintf(&dup, `"k%d":%d`, i, i)
	}
	dup.WriteString(`,"k0":99},{`)
	for i := range 40 {
		if i > 0 {
			dup.WriteByte(',')
		}
		fmt.Fprintf(&dup, `"k%d":%d`, i, i)
	}
	dup.WriteString(`,"k0":88}]`)
	checkFormatted(t, []byte(dup.String()), wide)
}

// TestCompactMixedAverageWidth checks that unaligned compact arrays do not
// double-count separators when testing whether MinCompactArrayRowItems fit.
func TestCompactMixedAverageWidth(t *testing.T) {
	opt := DefaultOptions()
	opt.Width = 17 // indent=4 -> avail=13; 2 items of width 4 fit: "    1000, \"ab\"," = 15 <= 17
	opt.MinCompactArrayRowItems = 2
	got := checkFormatted(t, []byte(`[1000,"ab",2000,"cd",3000,"ef"]`), opt)
	want := "[\n    1000, \"ab\",\n    2000, \"cd\",\n    3000, \"ef\"\n]\n"
	if string(got) != want {
		t.Fatalf("got:\n%s\nwant:\n%s", got, want)
	}
}

// TestTableRespectsMaxKeyPadding checks that object-valued tables obey
// MaxKeyPadding instead of padding short keys arbitrarily.
func TestTableRespectsMaxKeyPadding(t *testing.T) {
	opt := DefaultOptions()
	opt.MaxKeyPadding = 0
	opt.Width = 65
	got := checkFormatted(t, []byte(`{"a":{"x":1},"very_long_key_name_exceeding_zero_padding":{"x":2}}`), opt)
	want := "{\n    \"a\": {\"x\": 1},\n    \"very_long_key_name_exceeding_zero_padding\": {\"x\": 2}\n}\n"
	if string(got) != want {
		t.Fatalf("got:\n%s\nwant:\n%s", got, want)
	}
}

// TestChunksWithoutStructurals is the regression test for a stage-2 reader
// that assumed every scanner chunk holds a structural byte: a long string or
// a run of whitespace crashed it. Controls sit just under and over the chunk
// size and at several multiples of it.
func TestChunksWithoutStructurals(t *testing.T) {
	chunk := scan.ChunkSize
	for _, n := range []int{chunk - 70, chunk - 2, chunk, chunk + 1, 3*chunk + 17} {
		long := strings.Repeat("x", n)
		escaped := strings.Repeat(`\"`, n/2)
		for _, src := range []string{
			`["` + long + `", 1]`,
			`{"k":"` + escaped + `"}`,
			strings.Repeat(" ", n) + `[1,` + strings.Repeat("\n", n) + `2]`,
		} {
			checkFormatted(t, []byte(src), DefaultOptions())
		}
		if _, err := Format([]byte(`"`+long), DefaultOptions()); err == nil {
			t.Fatalf("unterminated %d-byte string accepted", n)
		}
	}
}

// TestInlineWidthsMatchTape checks the coupling between stage 2 and the
// printer: every value's recorded width is the rune count of what inline
// writes, and every row a shape writes is exactly the shape's width.
func TestInlineWidthsMatchTape(t *testing.T) {
	r := rand.New(rand.NewPCG(13, 13))
	f, err := NewFormatter(DefaultOptions())
	if err != nil {
		t.Fatal(err)
	}
	runes := func(b []byte) int { return len([]rune(string(b))) }
	for range 300 {
		var b strings.Builder
		genValue(r, &b, 0)
		src := []byte(b.String())
		if !f.b.build(src) {
			t.Fatalf("generated document rejected: %q", src)
		}
		p := &f.p
		p.src, p.tape = src, f.b.tape
		for i := range p.tape {
			c := &p.tape[i]
			p.out = p.out[:0]
			p.inline(i)
			if w := runes(p.out); uint32(w) != c.width && c.width < satWidth {
				t.Fatalf("tape width %d, inline writes %d runes: %q", c.width, w, p.out)
			}
			if !c.isContainer() || c.count() == 0 {
				continue
			}
			sh, ok := p.columns(i, complexityLimit, satWidth, satWidth)
			if !ok {
				continue
			}
			for r := range sh.rows {
				p.out = p.out[:0]
				p.row(sh, r)
				if w := runes(p.out); w != sh.width {
					t.Fatalf("row width %d, shape width %d: %q", w, sh.width, p.out)
				}
			}
		}
	}
}

// TestRuneCountMatchesUTF8 checks runeCount against utf8.RuneCount itself:
// every sequence of up to three bytes, then random mixes of valid, truncated,
// overlong, surrogate and out-of-range sequences around 32 bytes long (where
// utf8.RuneCount switches to a heap copy).
func TestRuneCountMatchesUTF8(t *testing.T) {
	var b [3]byte
	for n := 1; n <= 3; n++ {
		for v := range 1 << (8 * n) {
			for k := range n {
				b[k] = byte(v >> (8 * k))
			}
			if got, want := runeCount(b[:n]), utf8.RuneCount(b[:n]); got != want {
				t.Fatalf("runeCount(%q) = %d, want %d", b[:n], got, want)
			}
		}
	}
	pieces := []string{"a", "é", "€", "𝄞", "\x80", "\xbf", "\xc0\x80", "\xe0\x80\x80", "\xed\xa0\x80", "\xf4\x90\x80\x80", "\xf0\x9d", "\xff"}
	r := rand.New(rand.NewPCG(7, 7))
	for range 20000 {
		var s []byte
		for len(s) < 20+r.IntN(40) {
			s = append(s, pieces[r.IntN(len(pieces))]...)
		}
		if got, want := runeCount(s), utf8.RuneCount(s); got != want {
			t.Fatalf("runeCount(%q) = %d, want %d", s, got, want)
		}
	}
}

// TestReusedFormatterDoesNotAllocate holds the design claim that no pass
// allocates per value: once a Formatter's buffers have grown, formatting
// the same document again allocates nothing. It covers every comparison
// document and benchmark document, including the downloaded corpus (see
// make corpus), whose non-ASCII strings once cost an allocation each
// (utf8.RuneCount).
func TestReusedFormatterDoesNotAllocate(t *testing.T) {
	if testing.Short() {
		t.Skip("generates 10 MiB of documents")
	}
	split := DefaultOptions()
	split.SplitArrayElementItems = 2
	docs := maps.Clone(corpus())
	for _, d := range compareDocs() {
		docs[d.name] = d.src
	}
	for _, opt := range []Options{DefaultOptions(), split} {
		f, err := NewFormatter(opt)
		if err != nil {
			t.Fatal(err)
		}
		for name, src := range docs {
			dst, err := f.Append(nil, src) // grow the buffers
			if err != nil {
				t.Fatal(err)
			}
			if n := testing.AllocsPerRun(2, func() { dst, _ = f.Append(dst[:0], src) }); n != 0 {
				t.Errorf("%s (SplitArrayElementItems=%d): %v allocations per Append, want 0", name, opt.SplitArrayElementItems, n)
			}
		}
	}
}
