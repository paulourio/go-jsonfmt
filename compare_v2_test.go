//go:build goexperiment.jsonv2

package jsonfmt

import (
	"encoding/json/jsontext"
	jsonv2 "encoding/json/v2"
	"strings"
)

// With the jsonv2 experiment (the Go 1.27 default), encoding/json is
// reimplemented on the v2 engine:
// json.Indent becomes jsontext.AppendFormat with AllowDuplicateNames,
// AllowInvalidUTF8 and PreserveRawStrings (encoding/json/v2_indent.go), so it
// is named jsonv1-on-v2. Default v2 also rejects duplicate names (a name set
// per object), validates UTF-8, and rewrites string escapes; jsonv2-dupok
// turns off only the duplicate check. Our SIMD formatter runs here as
// simd-v2build, a control that must match simd from the other binary.
//
// jsonv2-marshal is a reference point, not a reformatter: the document is
// decoded once into the Go type a program would hold, and only
// jsonv2.Marshal with indentation is timed, with stock options (map order
// unspecified, numbers through float64), so its output differs from the
// input.
var (
	baselines = []formatter{
		reformatter("jsonv2", func(dst, src []byte) ([]byte, error) {
			return jsontext.AppendFormat(dst, src, jsontext.WithIndent("    "))
		}),
		reformatter("jsonv2-dupok", func(dst, src []byte) ([]byte, error) {
			return jsontext.AppendFormat(dst, src, jsontext.WithIndent("    "), jsontext.AllowDuplicateNames(true))
		}),
		reformatter("jsonv1-on-v2", indentV1),
		{"jsonv2-marshal", prepareMarshal},
	}
	ourKernels = []kernelChoice{{"simd-v2build", "avx2"}, {"simd-v2build", "neon"}}
)

// node is the Go type of one struct in the structs shapes (writeStruct).
type node struct {
	ID      int     `json:"id"`
	Name    string  `json:"name"`
	Score   float64 `json:"score"`
	Active  bool    `json:"active"`
	Payload string  `json:"payload,omitempty"`
	Items   []node  `json:"items,omitempty"`
}

// prepareMarshal decodes src into its natural Go type and returns the timed
// marshal step.
func prepareMarshal(src []byte) (func([]byte) ([]byte, error), error) {
	var v any
	switch {
	case src[0] == '[': // structs shapes: arrays of structs
		v = new([]node)
	case strings.Contains(string(src[:min(len(src), 64)]), "series_"):
		v = new(map[string][]any)
	default:
		v = new(map[string]any)
	}
	if err := jsonv2.Unmarshal(src, v); err != nil {
		return nil, err
	}
	return func([]byte) ([]byte, error) {
		return jsonv2.Marshal(v, jsontext.WithIndent("    "))
	}, nil
}
