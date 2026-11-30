//go:build !goexperiment.jsonv2

package jsonfmt

// Built with GOEXPERIMENT=nojsonv2 (jsonv2 is on by default since Go 1.27),
// json.Indent is the classic v1 scanner (encoding/json/indent.go). Our
// formatters run with every kernel here.
var (
	baselines  = []formatter{reformatter("jsonv1", indentV1)}
	ourKernels = []kernelChoice{{"scalar", "scalar"}, {"swar", "swar"}, {"simd", "avx2"}, {"simd", "neon"}}
)
