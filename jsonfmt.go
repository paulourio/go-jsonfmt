// Package jsonfmt formats JSON for people to read, fast.
//
// The output is valid JSON with the same values, member order, and literal
// spellings as the input; only whitespace changes. Instead of putting every
// value on its own line, the formatter picks a layout for each container,
// in the manner of FracturedJson:
//
//  1. Inline: the whole container on one line, when it fits within
//     Options.Width and nests at most Options.MaxInlineComplexity deep.
//  2. Compact: an array whose elements are too many for one line is written
//     several elements per line, aligned in columns when they share a shape.
//  3. Table: a container whose members are similar arrays or objects gets one
//     member per line with their fields aligned in columns.
//  4. Expanded: one member per line, each laid out recursively, with object
//     values aligned when the keys have similar widths.
//
// Start from DefaultOptions. The zero Options value is valid but turns every
// layout except expanded off (it keeps the default output bound):
//
//	opt := jsonfmt.DefaultOptions()
//	opt.Width, opt.Indent = 100, 2
//	out, err := jsonfmt.Format(src, opt)
//
// Parsing is split in two stages, as in simdjson. Stage 1 classifies 64
// bytes at a time with SIMD instructions where available (AVX2 on amd64, NEON
// on arm64, when built with GOEXPERIMENT=simd) or with portable SWAR code,
// and finds every structural byte. Stage 2 checks the grammar over those
// offsets and records a flat tape with each value's inline width, which the
// layout pass consults without re-reading the input.
//
// Every kernel produces identical output. The environment variable
// JSONFMT_KERNEL overrides the choice, for diagnosis and benchmarks: scalar,
// swar, avx2 or neon, where the CPU supports it. Kernel names may change
// between releases.
//
// # Compatibility
//
// The API follows semantic versioning. The output is part of the contract
// too, because tools compare it byte for byte (jsonfmt -check): a patch
// release never changes the output for given Options, and a minor release
// that changes a layout says so in its release notes.
//
// The package requires a 64-bit platform: offsets are 32-bit and input sizes
// up to MaxInputSize must fit in an int.
package jsonfmt

import (
	"errors"
	"fmt"
	"math"
	"os"
	"strings"
	"unsafe"

	"github.com/paulourio/go-jsonfmt/internal/scan"
)

// Options controls the layout and the output bound. NewFormatter rejects a
// field outside the range given in its comment. Widths count runes, with each
// byte of invalid UTF-8 counting as one.
//
// A zero field means its literal value, which for the Max and Min fields
// turns that layout feature off. The exception is MaxOutputRatio, where zero
// selects the default bound, so that leaving a field out never removes a
// safety limit. Fields added in later releases follow the same rule, with
// zero keeping the earlier output.
type Options struct {
	// Width is the line width the formatter fits lines into, 0 to 1<<20.
	// A line exceeds it only when a single scalar or key does not fit.
	Width int
	// Indent is the number of spaces per nesting level, 0 to 64.
	// Indentation stops growing at half of Width (but always allows one
	// level), so deep documents keep room for content and output grows
	// linearly with nesting depth, not quadratically.
	Indent int
	// MaxInlineComplexity is the deepest nesting of a container written on
	// one line by itself: 1 allows [1, 2], 2 allows [[1], [2]], and 0 writes
	// no container inline by itself. Compact arrays and table rows still
	// write their elements and cells inline; disable those layouts with
	// MaxCompactArrayComplexity and MaxTableRowComplexity. 0 to 254.
	MaxInlineComplexity int
	// MaxCompactArrayComplexity is the deepest nesting of an array written
	// several elements per line. 0 disables the compact layout. 0 to 254.
	MaxCompactArrayComplexity int
	// MinCompactArrayRowItems is the number of elements that must fit on a
	// line for the compact layout to be used, 0 to 1<<19 (0 acts as 1).
	MinCompactArrayRowItems int
	// MaxTableRowComplexity is the deepest nesting of a table row. 0
	// disables tables. 0 to 254.
	MaxTableRowComplexity int
	// MaxKeyPadding is the largest difference between key widths in an
	// expanded or table object for its values to be aligned, 0 to 1<<20.
	// FracturedJson calls it MaxPropNamePadding.
	MaxKeyPadding int
	// SplitArrayElementItems is the smallest member count of a container
	// element that forces a multi-element array to place each element on its
	// own line (skipping the inline and compact layouts, and keeping any
	// enclosing inline container or table row from flattening the array onto
	// one line). 0 disables this rule, keeping the earlier output. 0 to 1<<19.
	SplitArrayElementItems int
	// MaxOutputRatio bounds the output of each document to this many times
	// the input size, plus 1 MiB so that small documents can always expand;
	// formatting stops with ErrOutputTooLarge beyond it. 0 selects the
	// default of 16, and -1 removes the bound. -1 to 1<<16. Deeply nested
	// input expands by up to about Width/2 at the defaults, and a large
	// MaxKeyPadding pads every key of an object to its longest, so keep a
	// bound when formatting untrusted input.
	MaxOutputRatio int
}

// Option limits enforced by NewFormatter, which the Options comments repeat.
const (
	widthLimit = 1 << 20
	// rowItemsLimit bounds MinCompactArrayRowItems and SplitArrayElementItems:
	// an element needs at least two columns (one character and a comma), so no
	// line holds more.
	rowItemsLimit = widthLimit / 2
	indentLimit   = 64
	// complexityLimit is the deepest nesting the tape records exactly; deeper
	// values saturate above it, so they exceed every complexity option.
	complexityLimit = satCplx - 1
	// outputRatioLimit bounds Options.MaxOutputRatio, keeping
	// ratio * MaxInputSize within an int.
	outputRatioLimit = 1 << 16
)

// defaultOutputRatio is the output bound used when Options.MaxOutputRatio
// is 0.
const defaultOutputRatio = 16

// outputSlack is added to every output bound, so that small documents can
// always expand into a readable layout.
const outputSlack = 1 << 20

// DefaultOptions returns the options the jsonfmt command uses by default,
// which follow FracturedJson's defaults, with the default output bound.
func DefaultOptions() Options {
	return Options{
		Width:                     120,
		Indent:                    4,
		MaxInlineComplexity:       2,
		MaxCompactArrayComplexity: 2,
		MinCompactArrayRowItems:   3,
		MaxTableRowComplexity:     2,
		MaxKeyPadding:             16,
		MaxOutputRatio:            defaultOutputRatio,
	}
}

// kernels lists the stage-1 kernel names this CPU can run, slowest first.
func kernels() []string {
	var names []string
	for _, k := range scan.Kernels() {
		names = append(names, k.Name)
	}
	return names
}

// MaxInputSize is the largest input Format accepts, in bytes: offsets are
// 32-bit, and the value math.MaxUint32 itself is reserved as the scanner's
// end-of-input offset. Formatting needs about 16 bytes of memory per JSON
// value besides the output, so a document of small values can take several
// times its size. A later release may raise it.
const MaxInputSize = math.MaxUint32 - 1

var (
	// ErrInvalidOptions is returned, wrapped, when an Options field is out
	// of range, or when JSONFMT_KERNEL names a kernel this CPU cannot run.
	ErrInvalidOptions = errors.New("jsonfmt: invalid options")
	// ErrInputTooLarge is returned, wrapped, when the input exceeds
	// MaxInputSize.
	ErrInputTooLarge = errors.New("jsonfmt: input too large")
	// ErrOutputTooLarge is returned, wrapped, when the output would exceed
	// the bound set by Options.MaxOutputRatio.
	ErrOutputTooLarge = errors.New("jsonfmt: output too large")
	// ErrInternal is returned, wrapped, if the fast validator rejects input
	// that the reference validator accepts. It indicates a bug.
	ErrInternal = errors.New("jsonfmt: internal error")
)

// SyntaxError describes malformed JSON input. Msg is meant for people, and
// its wording may change in any release; Offset, Line and Column are exact.
type SyntaxError struct {
	Msg    string
	Offset int // byte offset of the error in the input
	Line   int // 1-based line number
	Column int // 1-based column, in runes
}

func (e *SyntaxError) Error() string {
	return fmt.Sprintf("%d:%d: %s", e.Line, e.Column, e.Msg)
}

// Format parses src as a single JSON value and returns it laid out according
// to opt, followed by a newline. Malformed input yields a *SyntaxError.
func Format(src []byte, opt Options) ([]byte, error) {
	f, err := NewFormatter(opt)
	if err != nil {
		return nil, err
	}
	return f.Append(nil, src)
}

// Formatter formats documents with fixed options, reusing its buffers
// between calls; a buffer that grows beyond keptBufferSize for one document
// is dropped afterwards. A Formatter must not be used concurrently.
type Formatter struct {
	b        builder
	p        printer
	maxInput int // MaxInputSize; tests lower it to cross the bound
	keep     int // keptBufferSize; tests lower it to cross the bound
}

// keptBufferSize bounds, in bytes, each buffer a Formatter keeps between
// documents, so that one huge document does not pin its memory for the
// Formatter's lifetime.
const keptBufferSize = 64 << 20

// NewFormatter returns a Formatter for opt, or an error wrapping
// ErrInvalidOptions if a field is out of range.
func NewFormatter(opt Options) (*Formatter, error) {
	return newFormatter(opt, os.Getenv(kernelEnv))
}

// kernelEnv names the environment variable that overrides the stage-1 kernel.
const kernelEnv = "JSONFMT_KERNEL"

// newFormatter is NewFormatter with the stage-1 kernel named by kernel, or
// the fastest when kernel is "".
func newFormatter(opt Options, kernel string) (*Formatter, error) {
	for _, f := range []struct {
		name     string
		val, max int
	}{
		{"Width", opt.Width, widthLimit},
		{"Indent", opt.Indent, indentLimit},
		{"MaxInlineComplexity", opt.MaxInlineComplexity, complexityLimit},
		{"MaxCompactArrayComplexity", opt.MaxCompactArrayComplexity, complexityLimit},
		{"MinCompactArrayRowItems", opt.MinCompactArrayRowItems, rowItemsLimit},
		{"MaxTableRowComplexity", opt.MaxTableRowComplexity, complexityLimit},
		{"MaxKeyPadding", opt.MaxKeyPadding, widthLimit},
		{"SplitArrayElementItems", opt.SplitArrayElementItems, rowItemsLimit},
	} {
		if f.val < 0 || f.val > f.max {
			return nil, fmt.Errorf("%w: %s is %d, want 0 to %d", ErrInvalidOptions, f.name, f.val, f.max)
		}
	}
	if r := opt.MaxOutputRatio; r < -1 || r > outputRatioLimit {
		return nil, fmt.Errorf("%w: MaxOutputRatio is %d, want -1 to %d", ErrInvalidOptions, r, outputRatioLimit)
	}
	k := scan.Best()
	if kernel != "" {
		var ok bool
		if k, ok = scan.Lookup(kernel); !ok {
			return nil, fmt.Errorf("%w: %s=%s is not available on this CPU; want one of %s",
				ErrInvalidOptions, kernelEnv, kernel, strings.Join(kernels(), ", "))
		}
	}
	p := printer{opt: opt, indentCap: 1, ratio: opt.MaxOutputRatio, slack: outputSlack}
	if opt.Indent > 0 {
		p.indentCap = max(1, opt.Width/2/opt.Indent)
	}
	if p.ratio == 0 {
		p.ratio = defaultOutputRatio
	}
	return &Formatter{b: builder{kernel: k}, p: p, maxInput: MaxInputSize, keep: keptBufferSize}, nil
}

// Append appends the formatted form of src to dst and returns the extended
// buffer. On error it returns dst unchanged. dst may overlap src.
func (f *Formatter) Append(dst, src []byte) ([]byte, error) {
	if len(src) > f.maxInput {
		return dst, fmt.Errorf("%w: %d bytes, more than MaxInputSize (%d)", ErrInputTooLarge, len(src), f.maxInput)
	}
	defer f.release()
	if !f.b.build(src) {
		if err := syntaxError(src); err != nil {
			return dst, err
		}
		return dst, fmt.Errorf("%w: fast path rejected input near offset %d that the reference validator accepts",
			ErrInternal, f.b.errOffset())
	}
	if !overlaps(dst, src) {
		return f.p.print(dst, src, f.b.tape)
	}
	// Appending to dst would overwrite src while the printer still copies
	// spans out of it, so format into a buffer of its own and append that.
	out, err := f.p.print(nil, src, f.b.tape)
	if err != nil {
		return dst, err
	}
	return append(dst, out...), nil
}

// release drops the references to the last document, so that a Formatter
// kept between calls does not keep its input or output alive, and drops any
// buffer that grew beyond keptBufferSize.
func (f *Formatter) release() {
	f.b.release(f.keep)
	f.p.release(f.keep)
}

// overlaps reports whether appending to dst can write into src's memory.
func overlaps(dst, src []byte) bool {
	if cap(dst) == 0 || len(src) == 0 {
		return false
	}
	d := uintptr(unsafe.Pointer(unsafe.SliceData(dst)))
	s := uintptr(unsafe.Pointer(unsafe.SliceData(src)))
	return d < s+uintptr(len(src)) && s < d+uintptr(cap(dst))
}
