# TODO

Open backlog items. Each performance item needs a pinned, interleaved A/B before it ships.

## Backlog

- Report to the Go compiler: `ZeroUpper32Bits` (`cmd/compile/internal/ssa/rewrite.go`) does not list `VPMOVMSKB`, so each `uint64(mask.ToBits())` keeps a redundant `MOVL r, r`, twelve per AVX2 block.
- On macOS, wire `renamex_np(..., RENAME_SWAP)` in `cmd/jsonfmt` so `-w` matches Linux's atomic exchange check.
