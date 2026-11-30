# TODO

Open items from the second deep review (2026-11-29). Each performance item needs a pinned, interleaved A/B before it ships.

## Measure, then keep or drop

- AVX2 kernel: call `ToBits()` next to each compare and drop `join`, which removes three vector spills and all stack traffic from the loop (84 to 77 instructions per block at `GOAMD64=v3`). Measure with `BenchmarkClassify` and `BenchmarkStage1`.
- `checkEscapes`: replace the `switch` with a simple-escape table and a branch-free `\u` hex check (39 branches to 15). Measure on escape-heavy text.
- Stage 1: run `structure` once per chunk with the carried state in locals instead of once per block. The reviewer rated the gain low-confidence, because of new spills.
- One-shot `Format`: size the output and the tape up front (see the roadmap in `docs/design.md`).
- Rune counting: the text documents ran about 30% slower after widths became exact; measure what remains now that the heap copy is gone.
- Row pruning: confirm that rebuilding a too-wide table shape costs no throughput. Run `BenchmarkCompare` against a build that skips pruning (an overlay of `table.go` whose `columns` returns after the first shape).
- NEON, on an M4: compute the control class as `0x20 > x`, and store mask pairs with one vector store (the latter needs `unsafe`).

## Upstream

- Report to the Go compiler: `ZeroUpper32Bits` (`cmd/compile/internal/ssa/rewrite.go`) does not list `VPMOVMSKB`, so each `uint64(mask.ToBits())` keeps a redundant `MOVL r, r`, twelve per AVX2 block.

## Polish

- Keep one copy of each repeated fact: the "16 bytes per JSON value" note, and the document descriptions in `scripts/comparereport.sh`, which restate `compare_test.go`.
- Share the two benchmark corpora's generate-then-indent helper and the stage-1 benchmark body; give `shapes` a decode target instead of sniffing documents in `compare_v2_test.go`.
- Merge `scripts/cpuload.sh` and `scripts/idlecpu.sh`'s per-CPU load code, and make both reports print their environment the same way.
