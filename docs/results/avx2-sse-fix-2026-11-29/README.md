# AVX2 legacy-SSE fix, 2026-11-29

Raw results behind the fix record in [design.md](../../design.md#kernels-and-dispatch). They are historical: they predate the hardening and review changes, so they are not regenerated.

- `classify-before.txt`, `classify-after.txt`: `BenchmarkClassify` with the first AVX2 kernel (a composite-literal store compiled to legacy-SSE `MOVUPS`) and with fields stored one by one plus `VZEROUPPER`, six interleaved rounds each on CPU 8 of an i9-13900K.
- `format-old-simd.txt`, `format-simd.txt`, `format-generic.txt`: `BenchmarkFormat` with the old AVX2 kernel, the fixed one, and the SWAR build, six interleaved rounds on CPU 8.
- `stage1.txt`: stage 1 per kernel with the fixed kernel.
- `load-before.txt`, `load-after.txt`: per-CPU load around the `BenchmarkFormat` run. CPU 8 was 14.9% busy in the 2 s before it, above the 10% guideline; the rounds were interleaved, and the effect (about 2x) is far larger than the run-to-run spread.

Summaries: `benchstat before=classify-before.txt after=classify-after.txt` and `benchstat before=format-old-simd.txt after=format-simd.txt`.
