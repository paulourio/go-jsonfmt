package jsonfmt

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"math/rand/v2"
	"strings"
	"testing"
	"unicode/utf8"
)

// checkFormatted asserts the formatter's contract on one valid input: the
// output is valid, differs from src only in insignificant whitespace, is a
// fixed point, ends in one newline, and has no trailing spaces.
func checkFormatted(t *testing.T, src []byte, opt Options) []byte {
	t.Helper()
	out, err := Format(src, opt)
	if err != nil {
		t.Fatalf("Format(%q): %v", src, err)
	}
	if !json.Valid(out) {
		t.Fatalf("Format(%q) is not valid JSON:\n%s", src, out)
	}
	var a, b bytes.Buffer
	if cerr := json.Compact(&a, src); cerr != nil {
		t.Fatal(cerr)
	}
	if cerr := json.Compact(&b, out); cerr != nil {
		t.Fatal(cerr)
	}
	if !bytes.Equal(a.Bytes(), b.Bytes()) {
		t.Fatalf("Format changed more than whitespace:\n in: %s\nout: %s", a.Bytes(), b.Bytes())
	}
	again, err := Format(out, opt)
	if err != nil || !bytes.Equal(again, out) {
		t.Fatalf("Format is not idempotent (err %v):\nfirst:\n%s\nsecond:\n%s", err, out, again)
	}
	if !bytes.HasSuffix(out, []byte("\n")) || bytes.HasSuffix(out, []byte("\n\n")) {
		t.Fatalf("output must end in exactly one newline: %q", out)
	}
	for line := range bytes.SplitSeq(out, []byte("\n")) {
		if bytes.HasSuffix(line, []byte(" ")) {
			t.Fatalf("trailing space in line %q of\n%s", line, out)
		}
		if w := utf8.RuneCount(line); w > opt.Width && innerCommas(line) > 0 {
			t.Fatalf("line of width %d > %d holds more than one value: %q", w, opt.Width, line)
		}
	}
	if opt.SplitArrayElementItems > 0 {
		checkSplitArrays(t, out, opt.SplitArrayElementItems)
	}
	return out
}

// checkSplitArrays independently scans valid formatted JSON output and asserts
// that no array of >= 2 elements containing a container element with >= k
// members puts multiple elements (or its brackets and elements) on one line.
func checkSplitArrays(t *testing.T, out []byte, k int) {
	t.Helper()
	type frame struct {
		isArray     bool
		expectKey   bool
		openLine    int
		count       int
		hasBigChild bool
		prevEndLine int
		sameLine    bool
	}
	var stack []frame
	line := 1
	finishValue := func(isContainer bool, childCount, startLine, endLine int) {
		if len(stack) == 0 {
			return
		}
		top := &stack[len(stack)-1]
		if top.isArray {
			if top.count == 0 {
				if startLine <= top.openLine {
					top.sameLine = true
				}
			} else if startLine <= top.prevEndLine {
				top.sameLine = true
			}
			if isContainer && childCount >= k {
				top.hasBigChild = true
			}
		}
		top.count++
		top.prevEndLine = endLine
	}
	for i := 0; i < len(out); {
		switch c := out[i]; c {
		case ' ', '\t', '\r':
			i++
		case '\n':
			line++
			i++
		case ',':
			if len(stack) > 0 && !stack[len(stack)-1].isArray {
				stack[len(stack)-1].expectKey = true
			}
			i++
		case ':':
			if len(stack) > 0 {
				stack[len(stack)-1].expectKey = false
			}
			i++
		case '[', '{':
			isArr := c == '['
			stack = append(stack, frame{isArray: isArr, expectKey: !isArr, openLine: line})
			i++
		case ']', '}':
			f := stack[len(stack)-1]
			stack = stack[:len(stack)-1]
			if f.isArray && f.count >= 2 && f.hasBigChild && (f.sameLine || line <= f.prevEndLine) {
				t.Fatalf("SplitArrayElementItems=%d: splitting array has elements on one line:\n%s", k, out)
			}
			finishValue(true, f.count, f.openLine, line)
			i++
		case '"':
			startLine := line
			i++
			for i < len(out) {
				if out[i] == '\\' {
					i += 2
					continue
				}
				if out[i] == '"' {
					i++
					break
				}
				i++
			}
			if len(stack) > 0 && !stack[len(stack)-1].isArray && stack[len(stack)-1].expectKey {
				continue
			}
			finishValue(false, 0, startLine, line)
		default:
			startLine := line
			for i < len(out) && !delimiter[out[i]] {
				i++
			}
			finishValue(false, 0, startLine, line)
		}
	}
}

// innerCommas counts the commas outside strings on a line, except a final
// trailing one. A line wider than Width must have none: the layouts may
// overflow only with a single scalar or key (with its opening bracket),
// never with two values or a multi-member container written inline.
func innerCommas(line []byte) int {
	n, inString, escaped := 0, false, false
	trimmed := bytes.TrimRight(line, " ")
	for i, c := range trimmed {
		switch {
		case inString:
			switch {
			case escaped:
				escaped = false
			case c == '\\':
				escaped = true
			case c == '"':
				inString = false
			}
		case c == '"':
			inString = true
		case c == ',' && i < len(trimmed)-1:
			n++
		}
	}
	return n
}

func TestGolden(t *testing.T) {
	narrow := DefaultOptions()
	narrow.Width = 40
	wide := DefaultOptions()
	wide.Width = 60
	noInline := DefaultOptions()
	noInline.MaxInlineComplexity = 0
	shallow := wide // containers nested in rows force a table
	shallow.MaxInlineComplexity = 1
	width44, width52 := DefaultOptions(), DefaultOptions()
	width44.Width, width52.Width = 44, 52
	compact56 := DefaultOptions()
	compact56.Width, compact56.MaxCompactArrayComplexity, compact56.MaxTableRowComplexity = 56, 3, 0
	// Expected outputs are raw strings so their column alignment is visible.
	tests := []struct {
		name string
		opt  Options
		in   string
		want string
	}{
		{"scalar", DefaultOptions(), ` 12.50e+3 `, `12.50e+3` + "\n"},
		{"string escapes kept", DefaultOptions(), `"a\u00e9\n\/"`, `"a\u00e9\n\/"` + "\n"},
		{"empty containers", DefaultOptions(), `[ { }, [ ] ]`, `[{}, []]` + "\n"},
		{"inline nested padding", DefaultOptions(), `[1,{"b":2}]`, `[ 1, {"b": 2} ]` + "\n"},
		{
			"too deep to inline", DefaultOptions(),
			`{"a":{"b":{"c":1}}}`,
			`{
    "a": { "b": {"c": 1} }
}
`,
		},
		{
			"aligned keys", wide,
			`{"a":1,"bbbb":"two","cc":[1,2,3,4,5,6,7,8,9,10,11,12]}`,
			`{
    "a":    1,
    "bbbb": "two",
    "cc":   [1, 2, 3, 4, 5, 6, 7, 8, 9, 10, 11, 12]
}
`,
		},
		{
			"compact numbers decimal-aligned", narrow,
			`[1.5,22.25,3,4,5,6,7,8,9,10,11,12,13,14,15,16]`,
			`[
     1.5,  22.25,  3,     4,     5,
     6,     7,     8,     9,    10,
    11,    12,    13,    14,    15,
    16
]
`,
		},
		{
			"compact exponents right-aligned", narrow,
			`[1e5,22,3,4,5,6,7,8,9,10,11,12,13,14,15,16,17,18,19,20]`,
			`[
    1e5,  22,   3,   4,   5,   6,   7,
      8,   9,  10,  11,  12,  13,  14,
     15,  16,  17,  18,  19,  20
]
`,
		},
		{
			"table with missing column", DefaultOptions(),
			`[{"id":1,"name":"Bob","email":"bob@example.com","active":true},{"id":22,"name":"Carol","active":false},{"id":333,"name":"Dan","email":"d@x.io","active":true}]`,
			`[
    {"id":   1, "name": "Bob",   "email": "bob@example.com", "active": true },
    {"id":  22, "name": "Carol",                             "active": false},
    {"id": 333, "name": "Dan",   "email": "d@x.io",          "active": true }
]
`,
		},
		{
			"table of objects keyed by name", wide,
			`{"alice":{"age":30,"admin":true},"bob":{"age":4,"admin":false},"carol":{"age":101}}`,
			`{
    "alice": {"age":  30, "admin": true },
    "bob":   {"age":   4, "admin": false},
    "carol": {"age": 101                }
}
`,
		},
		{
			"keys out of order are never reordered", wide,
			`[{"a":1,"b":2,"c":"xxxxxxxxxxxx"},{"b":3,"a":4,"c":"yyyyyyyyyyyyy"}]`,
			`[
    {"a": 1, "b": 2, "c": "xxxxxxxxxxxx"},
    {"b": 3, "a": 4, "c": "yyyyyyyyyyyyy"}
]
`,
		},
		{
			"non-ASCII counts runes", wide,
			`[{"k":"é","n":1,"pad":"xxxxxxxxxxxxx"},{"k":"abc","n":2,"pad":"xxxxxxxxxxxxx"}]`,
			`[
    {"k": "é",   "n": 1, "pad": "xxxxxxxxxxxxx"},
    {"k": "abc", "n": 2, "pad": "xxxxxxxxxxxxx"}
]
`,
		},
		{
			// FracturedJson's own example: nested objects in a column get
			// columns of their own, so x and y line up across rows.
			"nested table columns", DefaultOptions(),
			`{"SimilarObjects":[{"type":"turret","hp":400,"loc":{"x":47,"y":-4},"flags":"S"},` +
				`{"type":"assassin","hp":80,"loc":{"x":12,"y":6},"flags":"Q"},` +
				`{"type":"berserker","hp":150,"loc":{"x":0,"y":0}},` +
				`{"type":"pittrap","loc":{"x":10,"y":-14},"flags":"S,I"}]}`,
			`{
    "SimilarObjects": [
        { "type": "turret",    "hp": 400, "loc": {"x": 47, "y":  -4}, "flags": "S"   },
        { "type": "assassin",  "hp":  80, "loc": {"x": 12, "y":   6}, "flags": "Q"   },
        { "type": "berserker", "hp": 150, "loc": {"x":  0, "y":   0}                 },
        { "type": "pittrap",              "loc": {"x": 10, "y": -14}, "flags": "S,I" }
    ]
}
`,
		},
		{
			"nested arrays align by position", shallow,
			`[{"a":[1,22],"b":1},{"a":[333],"b":2},{"b":3}]`,
			`[
    { "a": [  1, 22], "b": 1 },
    { "a": [333    ], "b": 2 },
    {                 "b": 3 }
]
`,
		},
		{
			"nested values of different kinds stay inline", shallow,
			`[{"a":{"x":1},"b":1},{"a":[2],"b":2}]`,
			`[
    { "a": {"x": 1}, "b": 1 },
    { "a": [2],      "b": 2 }
]
`,
		},
		{
			"nested two levels deep", shallow,
			`[[{"k":1,"v":"a"},{"k":22,"v":"bb"}],[{"k":333,"v":"c"}]]`,
			`[
    [ {"k":   1, "v": "a"}, {"k": 22, "v": "bb"} ],
    [ {"k": 333, "v": "c"}                       ]
]
`,
		},
		{
			// The nested shape of "loc" would make the rows 50 wide; dropping
			// it writes the objects inline, padded, and the table fits in 44.
			"nested columns pruned to fit", width44,
			`[{"id":1,"loc":{"x":1,"y":2}},{"id":22,"loc":{"x":3,"z":4}},{"id":3,"loc":{"y":5,"z":6}}]`,
			`[
    { "id":  1, "loc": {"x": 1, "y": 2} },
    { "id": 22, "loc": {"x": 3, "z": 4} },
    { "id":  3, "loc": {"y": 5, "z": 6} }
]
`,
		},
		{
			"nested columns kept when they fit", width52,
			`[{"id":1,"loc":{"x":1,"y":2}},{"id":22,"loc":{"x":3,"z":4}},{"id":3,"loc":{"y":5,"z":6}}]`,
			`[
    { "id":  1, "loc": {"x": 1, "y": 2        } },
    { "id": 22, "loc": {"x": 3,         "z": 4} },
    { "id":  3, "loc": {        "y": 5, "z": 6} }
]
`,
		},
		{
			// Aligning the objects' keys would make each element 27 wide,
			// too wide for three per line; written inline they fit.
			"compact elements pruned to fit", compact56,
			`[[1,{"x":1}],[2,{"y":2}],[3,{"z":3}],[4,{"x":4}],[5,{"y":5}],[6,{"z":6}]]`,
			`[
    [ 1, {"x": 1} ], [ 2, {"y": 2} ], [ 3, {"z": 3} ],
    [ 4, {"x": 4} ], [ 5, {"y": 5} ], [ 6, {"z": 6} ]
]
`,
		},
		{
			"inline disabled", noInline,
			`[1,[2]]`,
			`[
    1,
    [
        2
    ]
]
`,
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got := checkFormatted(t, []byte(tc.in), tc.opt)
			if string(got) != tc.want {
				t.Errorf("got:\n%s\nwant:\n%s", got, tc.want)
			}
		})
	}
}

func TestSyntaxErrors(t *testing.T) {
	tests := []struct{ in, want string }{
		{``, "1:1: expected JSON value, found end of input"},
		{`[1,]`, `1:4: expected JSON value, found ']'`},
		{"{\n  \"a\" 1}", `2:7: expected ':' after object key, found '1'`},
		{`"ab`, "1:4: unterminated string"},
		{"\"a\x01\"", `1:3: invalid control character '\x01' in string`},
		{`"\x"`, `1:3: invalid escape character 'x' in string`},
		{`"\u12g4"`, `1:6: invalid \u escape: expected hex digit, found 'g'`},
		{`[1 2]`, `1:4: expected ',' or ']', found '2'`},
		{`01`, `1:2: unexpected '1' after top-level value`},
		{`tru`, `1:1: expected JSON value, found 't'`},
		{`1 é`, `1:3: unexpected 'é' after top-level value`},
		{"\xef\xbb\xbf{}", `1:1: expected JSON value, found '\ufeff'`},
		{strings.Repeat("[", maxNesting+1), "1:10001: exceeded max nesting depth of 10000"},
	}
	for _, tc := range tests {
		_, err := Format([]byte(tc.in), DefaultOptions())
		var se *SyntaxError
		if !errors.As(err, &se) || se.Error() != tc.want {
			t.Errorf("Format(%q) error = %v, want %s", tc.in, err, tc.want)
		}
	}
}

func TestInvalidOptions(t *testing.T) {
	opt := DefaultOptions()
	opt.Indent = -1
	if _, err := Format([]byte(`1`), opt); !errors.Is(err, ErrInvalidOptions) {
		t.Fatalf("err = %v, want ErrInvalidOptions", err)
	}
}

// genValue writes a random JSON value biased toward the shapes the layouts
// care about: arrays of similar objects, number lists, nesting, odd strings.
func genValue(r *rand.Rand, b *strings.Builder, depth int) {
	ws := func() {
		if r.IntN(4) == 0 {
			b.WriteString([]string{" ", "\n", "\t", "\r\n  "}[r.IntN(4)])
		}
	}
	ws()
	defer ws()
	switch k := r.IntN(10); {
	case depth > 4 || k < 3:
		b.WriteString(genScalar(r))
	case k < 5: // array of similar objects
		keys := []string{`"id"`, `"name"`, `"v"`, `"tags"`, `"é"`}
		n := r.IntN(6)
		b.WriteByte('[')
		for i := range n {
			if i > 0 {
				b.WriteByte(',')
			}
			b.WriteByte('{')
			first := true
			for _, k := range keys {
				if r.IntN(4) == 0 {
					continue
				}
				if !first {
					b.WriteByte(',')
				}
				first = false
				b.WriteString(k + ":")
				genValue(r, b, depth+2)
			}
			b.WriteByte('}')
		}
		b.WriteByte(']')
	case k < 8:
		b.WriteByte('[')
		for i := range r.IntN(30) {
			if i > 0 {
				b.WriteByte(',')
			}
			genValue(r, b, depth+1)
		}
		b.WriteByte(']')
	default:
		b.WriteByte('{')
		for i := range r.IntN(6) {
			if i > 0 {
				b.WriteByte(',')
			}
			fmt.Fprintf(b, `"k%d%s":`, r.IntN(8), strings.Repeat("x", r.IntN(20)))
			genValue(r, b, depth+1)
		}
		b.WriteByte('}')
	}
}

func genScalar(r *rand.Rand) string {
	return []string{
		"0", "-1", "3.14", "1e10", "-2.5E-3", "123456789", "0.000", "true", "false", "null",
		`""`, `"x"`, `"héllo wörld"`, `"tab\there"`, `"q\"uote\\"`, `"\u00e9\ud83d\ude00"`, `"日本語"`,
		`"` + strings.Repeat("long ", 30) + `"`,
	}[r.IntN(18)]
}

func TestRandomDocuments(t *testing.T) {
	r := rand.New(rand.NewPCG(7, 8))
	split2 := DefaultOptions()
	split2.SplitArrayElementItems = 2
	deepSplit := Options{
		Width: 120, Indent: 2, MaxInlineComplexity: 4, MaxCompactArrayComplexity: 4,
		MinCompactArrayRowItems: 2, MaxTableRowComplexity: 4, MaxKeyPadding: 8,
		SplitArrayElementItems: 1,
	}
	opts := []Options{
		DefaultOptions(),
		{
			Width: 40, Indent: 2, MaxInlineComplexity: 1, MaxCompactArrayComplexity: 1,
			MinCompactArrayRowItems: 2, MaxTableRowComplexity: 1, MaxKeyPadding: 4,
		},
		{Width: 0, Indent: 1},
		split2,
		deepSplit,
	}
	for i := range 600 {
		var b strings.Builder
		genValue(r, &b, 0)
		checkFormatted(t, []byte(b.String()), opts[i%len(opts)])
	}
}

func TestSplitArrayElementItems(t *testing.T) {
	withK := func(base Options, k int) Options {
		base.SplitArrayElementItems = k
		return base
	}
	d := DefaultOptions()

	// Unchanged across all K = 0, 1, 2, 3.
	unchanged := []struct {
		name string
		opt  Options
		in   string
		want string
	}{
		{"scalar array inline", d, `[1,2,3]`, "[1, 2, 3]\n"},
		{
			"scalar array compact", func() Options { o := d; o.Width = 40; return o }(),
			`[1.5,22.25,3,4,5,6,7,8,9,10,11,12,13,14,15,16]`,
			`[
     1.5,  22.25,  3,     4,     5,
     6,     7,     8,     9,    10,
    11,    12,    13,    14,    15,
    16
]
`,
		},
		{"single-element object array", d, `[{"id":1,"name":"Bob"}]`, `[ {"id": 1, "name": "Bob"} ]` + "\n"},
		{"empty object elements", d, `[{},{}]`, `[{}, {}]` + "\n"},
		{"empty array elements", d, `[[],[]]`, `[[], []]` + "\n"},
		{"object with scalar array", d, `{"a":[1,2]}`, `{ "a": [1, 2] }` + "\n"},
	}
	for _, tc := range unchanged {
		for _, k := range []int{0, 1, 2, 3} {
			t.Run(fmt.Sprintf("%s/k=%d", tc.name, k), func(t *testing.T) {
				got := checkFormatted(t, []byte(tc.in), withK(tc.opt, k))
				if string(got) != tc.want {
					t.Errorf("got:\n%s\nwant:\n%s", got, tc.want)
				}
			})
		}
	}

	// 19x {"id": 1} goes compact at default width 120 when not split.
	nineteen := "[" + strings.TrimSuffix(strings.Repeat(`{"id":1},`, 19), ",") + "]"
	nineteenCompact := "[\n" +
		"    {\"id\": 1}, {\"id\": 1}, {\"id\": 1}, {\"id\": 1}, {\"id\": 1}, {\"id\": 1}, {\"id\": 1}, {\"id\": 1}, {\"id\": 1}, {\"id\": 1},\n" +
		"    {\"id\": 1}, {\"id\": 1}, {\"id\": 1}, {\"id\": 1}, {\"id\": 1}, {\"id\": 1}, {\"id\": 1}, {\"id\": 1}, {\"id\": 1}\n" +
		"]\n"
	nineteenTable := "[\n" + strings.Repeat("    {\"id\": 1},\n", 18) + "    {\"id\": 1}\n]\n"

	// 8x {"a": 1, "b": 2} exceeds 120 cols inline and packs compact when not split.
	eight2Key := "[" + strings.TrimSuffix(strings.Repeat(`{"a":1,"b":2},`, 8), ",") + "]"
	eight2KeyCompact := "[\n" +
		"    {\"a\": 1, \"b\": 2}, {\"a\": 1, \"b\": 2}, {\"a\": 1, \"b\": 2}, {\"a\": 1, \"b\": 2}, {\"a\": 1, \"b\": 2}, {\"a\": 1, \"b\": 2},\n" +
		"    {\"a\": 1, \"b\": 2}, {\"a\": 1, \"b\": 2}\n" +
		"]\n"
	eight2KeyTable := "[\n" + strings.Repeat("    {\"a\": 1, \"b\": 2},\n", 7) + "    {\"a\": 1, \"b\": 2}\n]\n"

	deep := d
	deep.MaxInlineComplexity = 3
	deep.MaxCompactArrayComplexity = 3
	deep.MaxTableRowComplexity = 3

	deepCompact := deep
	deepCompact.MinCompactArrayRowItems = 2

	cases := []struct {
		name string
		opt  Options
		in   string
		want string
	}{
		// 1-key object arrays: unchanged at K=0,2,3; split at K=1.
		{"1-key inline/k=0", withK(d, 0), `[{"id":1},{"id":2}]`, "[ {\"id\": 1}, {\"id\": 2} ]\n"},
		{"1-key inline/k=1", withK(d, 1), `[{"id":1},{"id":2}]`, "[\n    {\"id\": 1},\n    {\"id\": 2}\n]\n"},
		{"1-key inline/k=2", withK(d, 2), `[{"id":1},{"id":2}]`, "[ {\"id\": 1}, {\"id\": 2} ]\n"},
		{"1-key inline/k=3", withK(d, 3), `[{"id":1},{"id":2}]`, "[ {\"id\": 1}, {\"id\": 2} ]\n"},
		{"1-key compact/k=0", withK(d, 0), nineteen, nineteenCompact},
		{"1-key compact/k=1", withK(d, 1), nineteen, nineteenTable},
		{"1-key compact/k=2", withK(d, 2), nineteen, nineteenCompact},
		{"1-key compact/k=3", withK(d, 3), nineteen, nineteenCompact},

		// 2-key object arrays: inline/compact at K=0,3; table at K=1,2.
		{"2-key inline/k=0", withK(d, 0), `[{"id":1,"name":"Bob"},{"id":22,"name":"Carol"}]`, "[ {\"id\": 1, \"name\": \"Bob\"}, {\"id\": 22, \"name\": \"Carol\"} ]\n"},
		{"2-key inline/k=1", withK(d, 1), `[{"id":1,"name":"Bob"},{"id":22,"name":"Carol"}]`, "[\n    {\"id\":  1, \"name\": \"Bob\"  },\n    {\"id\": 22, \"name\": \"Carol\"}\n]\n"},
		{"2-key inline/k=2", withK(d, 2), `[{"id":1,"name":"Bob"},{"id":22,"name":"Carol"}]`, "[\n    {\"id\":  1, \"name\": \"Bob\"  },\n    {\"id\": 22, \"name\": \"Carol\"}\n]\n"},
		{"2-key inline/k=3", withK(d, 3), `[{"id":1,"name":"Bob"},{"id":22,"name":"Carol"}]`, "[ {\"id\": 1, \"name\": \"Bob\"}, {\"id\": 22, \"name\": \"Carol\"} ]\n"},
		{"2-key compact/k=0", withK(d, 0), eight2Key, eight2KeyCompact},
		{"2-key compact/k=2", withK(d, 2), eight2Key, eight2KeyTable},
		{"2-key compact/k=3", withK(d, 3), eight2Key, eight2KeyCompact},

		// Mixed object + scalar array: expands via members when split.
		{"mixed object+scalar/k=0", withK(d, 0), `[{"a":1,"b":2},3]`, "[ {\"a\": 1, \"b\": 2}, 3 ]\n"},
		{"mixed object+scalar/k=2", withK(d, 2), `[{"a":1,"b":2},3]`, "[\n    {\"a\": 1, \"b\": 2},\n    3\n]\n"},
		{"mixed object+scalar/k=3", withK(d, 3), `[{"a":1,"b":2},3]`, "[ {\"a\": 1, \"b\": 2}, 3 ]\n"},

		// 2D array: inline at K=0,3; 2-row table at K=1,2.
		{"2D array/k=0", withK(d, 0), `[[1,2],[3,4]]`, "[ [1, 2], [3, 4] ]\n"},
		{"2D array/k=2", withK(d, 2), `[[1,2],[3,4]]`, "[\n    [1, 2],\n    [3, 4]\n]\n"},
		{"2D array/k=3", withK(d, 3), `[[1,2],[3,4]]`, "[ [1, 2], [3, 4] ]\n"},

		// README "people"/"scores" example at default width 120.
		{
			"README people+scores at width 120/k=2", withK(d, 2),
			`{"people":[{"id":1,"name":"Bob","email":"bob@example.com"},{"id":22,"name":"Carol"}],"scores":[1.5,22.25,3]}`,
			`{
    "people": [
        {"id":  1, "name": "Bob",   "email": "bob@example.com"},
        {"id": 22, "name": "Carol"                            }
    ],
    "scores": [1.5, 22.25, 3]
}
`,
		},

		// Enclosing inline/compact/table ancestors at complexity 3 never flatten a splitting array.
		{
			"inline 3 ancestor/k=2", withK(deep, 2),
			`{"wrap":[{"a":1,"b":2},{"a":3,"b":4}]}`,
			`{
    "wrap": [
        {"a": 1, "b": 2},
        {"a": 3, "b": 4}
    ]
}
`,
		},
		{
			"compact 3 ancestor/k=2", withK(deepCompact, 2),
			`[[[1,2],[3,4]],[[5,6],[7,8]],[[9,10],[11,12]]]`,
			`[
    [
        [1, 2],
        [3, 4]
    ],
    [
        [5, 6],
        [7, 8]
    ],
    [
        [ 9, 10],
        [11, 12]
    ]
]
`,
		},
		{
			"table 3 nested-column ancestor/k=2", withK(deep, 2),
			`{"r1":[[1,2],[3,4]],"r2":[[5,6],[7,8]]}`,
			`{
    "r1": [
        [1, 2],
        [3, 4]
    ],
    "r2": [
        [5, 6],
        [7, 8]
    ]
}
`,
		},
		{
			"table 3 non-nested-column ancestor/k=2", withK(deep, 2),
			`[{"a":[[1,2],[3,4]],"b":1},{"a":[9],"b":2}]`,
			`[
    {
        "a": [
            [1, 2],
            [3, 4]
        ],
        "b": 1
    },
    { "a": [9], "b": 2 }
]
`,
		},
		{
			"table 3 heterogeneous-column ancestor/k=2", withK(deep, 2),
			`[{"a":[{"x":1,"y":2},{"x":3,"y":4}],"b":1},{"a":"s","b":2}]`,
			`[
    {
        "a": [
            {"x": 1, "y": 2},
            {"x": 3, "y": 4}
        ],
        "b": 1
    },
    {"a": "s", "b": 2}
]
`,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := checkFormatted(t, []byte(tc.in), tc.opt)
			if string(got) != tc.want {
				t.Errorf("got:\n%s\nwant:\n%s", got, tc.want)
			}
		})
	}
}

// TestValidityMatchesEncodingJSON mutates valid documents and checks that
// Format accepts exactly what json.Valid accepts.
func TestValidityMatchesEncodingJSON(t *testing.T) {
	r := rand.New(rand.NewPCG(9, 10))
	junk := []byte("\"\\{}[],: \x00\x1f\x7f\xffe.-+0tu")
	for range 20000 {
		var b strings.Builder
		genValue(r, &b, 2)
		src := []byte(b.String())
		for range 1 + r.IntN(3) {
			if len(src) == 0 {
				break
			}
			switch p := r.IntN(len(src)); r.IntN(3) {
			case 0:
				src[p] = junk[r.IntN(len(junk))]
			case 1:
				src = append(src[:p], src[p+1:]...)
			default:
				src = append(src[:p], append([]byte{junk[r.IntN(len(junk))]}, src[p:]...)...)
			}
		}
		_, err := Format(src, DefaultOptions())
		if valid := json.Valid(src); valid != (err == nil) {
			t.Fatalf("Format(%q): err = %v, json.Valid = %v", src, err, valid)
		}
	}
}

// TestKernelsAgree formats the same documents with every stage-1 kernel,
// selected through newFormatter.
func TestKernelsAgree(t *testing.T) {
	r := rand.New(rand.NewPCG(11, 12))
	var docs [][]byte
	for range 300 {
		var b strings.Builder
		genValue(r, &b, 0)
		docs = append(docs, []byte(b.String()))
	}
	names := kernels()
	want := make([][]byte, len(docs))
	for _, name := range names {
		f, err := newFormatter(DefaultOptions(), name)
		if err != nil {
			t.Fatal(err)
		}
		for i, d := range docs {
			out, err := f.Append(nil, d)
			if err != nil {
				t.Fatalf("%s: %v", name, err)
			}
			if want[i] == nil {
				want[i] = out
			} else if !bytes.Equal(out, want[i]) {
				t.Fatalf("kernel %s disagrees with %s on %q", name, names[0], d)
			}
		}
	}
}

func FuzzFormat(f *testing.F) {
	for _, s := range fuzzSeeds() {
		f.Add([]byte(s))
	}
	f.Fuzz(func(t *testing.T, src []byte) {
		_, err := Format(src, DefaultOptions())
		if valid := json.Valid(src); valid != (err == nil) {
			t.Fatalf("err = %v, json.Valid = %v", err, valid)
		}
		if err == nil {
			checkFormatted(t, src, DefaultOptions())
		}
	})
}
