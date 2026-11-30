# TODO

Open items from the second deep review (2026-11-29). Each performance item needs a pinned, interleaved A/B before it ships.

## Measure, then keep or drop

- NEON, in the tree but never run on hardware: the control class is `b < 0x20`, which frees the vector register whose spill the loop reloaded every block, and mask pairs go out in one vector store. The loop went from 120 to 112 instructions, with no stack access. On an M4, run the tests and time `BenchmarkClassify` and `BenchmarkStage1` against the previous kernel.

## Backlog

- Report to the Go compiler: `ZeroUpper32Bits` (`cmd/compile/internal/ssa/rewrite.go`) does not list `VPMOVMSKB`, so each `uint64(mask.ToBits())` keeps a redundant `MOVL r, r`, twelve per AVX2 block.
