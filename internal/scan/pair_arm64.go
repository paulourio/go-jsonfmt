//go:build goexperiment.simd && arm64

package scan

import "unsafe"

// pair returns the field at p and the one after it as an array, so that
// classifyNEON can store two masks with one vector store.
func pair(p *uint64) *[2]uint64 { return (*[2]uint64)(unsafe.Pointer(p)) }

// Each index is in range only when the pair classifyNEON stores occupies
// adjacent fields: Backslash after Quote, Op after Space, High after Ctl.
var (
	_ = [1]struct{}{}[unsafe.Offsetof(Masks{}.Backslash)-unsafe.Offsetof(Masks{}.Quote)-8]
	_ = [1]struct{}{}[unsafe.Offsetof(Masks{}.Op)-unsafe.Offsetof(Masks{}.Space)-8]
	_ = [1]struct{}{}[unsafe.Offsetof(Masks{}.High)-unsafe.Offsetof(Masks{}.Ctl)-8]
)
