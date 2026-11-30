//go:build !goexperiment.simd || !(amd64 || arm64)

package scan

func archKernel() (Kernel, bool) { return Kernel{}, false }
