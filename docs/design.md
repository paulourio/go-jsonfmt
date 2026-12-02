# go-jsonfmt design

The function `jsonfmt.Format` rewrites one JSON value with FracturedJson-style layout and changes nothing but whitespace: every byte of every string, number, and literal, and the order of every member, survive unchanged. The test suite checks that invariant with `json.Compact(in) == json.Compact(out)` on every formatted document. Format accepts exactly the documents `encoding/json.Valid` accepts (Go 1.27, v1 semantics: invalid UTF-8 and lone surrogates pass, control bytes and a byte-order mark fail). The fuzzer in `format_test.go` checks both properties.

Measured throughput lives in [benchmarks.md](benchmarks.md) and [compare.md](compare.md); this document cites no numbers of its own. The benchmark scripts that produce them are Linux-only (they pin cores with `taskset` and read `/proc`); the arm64 roadmap below says how to measure on macOS.

## Pipeline

Formatting runs three passes over flat buffers. No pass allocates per value: once a reused `Formatter`'s buffers have grown, formatting allocates nothing, which `TestReusedFormatterDoesNotAllocate` checks on every benchmark document and the benchmarks report as `allocs/op`.

1. **Stage 1, structural scan** (`internal/scan`). A kernel turns each 64-byte block into six bitmasks: quotes, backslashes, whitespace, operators, control bytes, and non-ASCII bytes. Portable bit arithmetic then resolves escape runs (the simdjson carry trick), string spans (prefix XOR), and scalar starts. It emits the offset of every operator outside strings, every unescaped quote, and the first byte of every number or literal. The same pass rejects control bytes inside strings, invalid escapes, and unterminated strings. The scanner works in 32 KiB chunks, so the mask array (24 KiB) and the offset buffer (at most 128 KiB) stay in L1 and L2.
2. **Stage 2, tape** (`tape.go`). An iterative state machine checks the grammar over the offsets and validates numbers and literals. It appends one 16-byte `tok` per scalar, key, or container. Closing a container records its inline width, its complexity (nesting depth below it), its member count, and a skip pointer past its subtree. Stage 2 reads string contents only to measure width, and only when the scanner saw a non-ASCII byte at or before the string: a string's width is its byte length when it lies before the first non-ASCII block, and its rune count otherwise (each byte of invalid UTF-8 counts as one). The count is `utf8.RuneCountInString` over a view of the bytes, because Go 1.27's `utf8.RuneCount` copies everything after the first non-ASCII byte to the heap once that exceeds 32 bytes: one allocation per long non-ASCII string.
3. **Layout** (`layout.go`, `table.go`). The printer walks the tape and picks, per container and in this order: inline, compact (several elements per line), table (rows of aligned columns), or expanded; `printer.value` holds that choice in one switch. Every decision reads widths from the tape, and output is copied from source spans. A table's row shape records where each row member sits (its tape index, column, and position within the column), so rows are written from the shape alone, in any order.

A `Formatter` that starts with empty buffers, as every `Format` call does, sizes them before growing them. The first tape entry reserves the whole tape from the density of stage 1's first chunk. Every entry takes at least two structural offsets (a scalar's start and the separator after it, a string's quotes, a container's brackets), so half the chunk's offsets, scaled to the input, covers a document of uniform density. That estimate is capped at 4 tape bytes per input byte, and the tape doubles past it. The printer reserves twice the root's inline width for the output. An output can never be shorter than that width, and is at most about twice it on the benchmark documents. A `dst` with room for the width is left alone. Growing by `append`'s steps instead, about 1.25 times each for large slices, allocated 6.6 to 23.9 times the input on the comparison documents; the sizing brings that to 2.2 to 5.9 times (`TestOneShotAllocation`).

Invalid input takes a slow path. When stage 1 or stage 2 rejects a document, `syntaxError` in `validate.go` re-validates it a byte at a time to report the exact line and column. Valid documents never pay for that re-validation.

## Kernels and dispatch

A kernel is a `scan.Kernel` value passed to `Scanner.Reset`; there is no package-level kernel state. The constructor `NewFormatter` picks `scan.Best()` unless the environment variable `JSONFMT_KERNEL` names another, which exists for diagnosis and benchmarks, since every kernel produces identical output. The override is an environment variable rather than an `Options` field so that kernel names stay out of the API, and so that a deployed program can bypass a suspect kernel without a code change; tests choose a kernel through the unexported `newFormatter`. The kernel boundary is deliberately narrow: `Classify(data []byte, out []Masks)` classifies whole blocks and does nothing else. Everything after classification is shared portable code, so a new instruction set needs one function and its differential test (`TestKernelsMatchReference` compares every kernel with a byte-at-a-time classifier on random blocks).

| Kernel | Build | Method |
| :--- | :--- | :--- |
| `scalar` | always | a 256-entry class table, one byte at a time; the baseline the others are measured against |
| `swar` | always | SWAR on `uint64`: exact per-byte zero tests and a multiply-based movemask |
| `avx2` | `GOEXPERIMENT=simd`, amd64 with AVX2 | two 32-byte loads per block; whitespace and operators via `VPSHUFB` nibble tables; `VPMOVMSKB` |
| `neon` | `GOEXPERIMENT=simd`, arm64 | four 16-byte loads; whitespace and operators via `TBL` nibble tables (`archsimd`'s `LookupOrZero`); movemask from pairwise adds (`ADDP`), then one `UZP1`/`UZP2` and one vector store per two classes |

The NEON kernel has been verified on Apple M4 hardware (`Mac16,10`, `darwin/arm64`) by executing cross-compiled test binaries across the default, `GOEXPERIMENT=simd`, and `GOEXPERIMENT=simd,nojsonv2` builds, in addition to the portable scalar model (`internal/scan/neon_model_test.go`), arm64 cross-linking, and `make kernel-asm` (no calls in the loop). No CI runner executes `.github/workflows` automatically, so ongoing arm64 coverage relies on running `make test` and `make fuzz` on an arm64 host.

Kernels must not mix legacy-SSE instructions with dirty YMM state. The first AVX2 kernel stored each block's masks with a composite literal, which the compiler copied with non-VEX `MOVUPS`. Every block then paid an SSE/AVX transition stall, and the kernel ran slower than the SWAR one (the raw before-and-after results are kept in [results/avx2-sse-fix-2026-11-29](results/avx2-sse-fix-2026-11-29)). Adding `VZEROUPPER` alone did not help, because the stall was inside the loop. Storing the fields one by one, and clearing the upper halves with `archsimd.ClearAVXUpperBits` before returning, fixed it. The target `make kernel-asm` now fails the build if a legacy-SSE instruction reappears in `classifyAVX2`, at both `GOAMD64=v1` (tests) and `v3` (releases and benchmarks). It reads the code with GNU `objdump`, because `go tool objdump` cannot decode the VEX `ANDN` that v3 emits and misreads the instructions after it.

The `archsimd` package still sits behind `GOEXPERIMENT=simd` in Go 1.27, and its API may change between releases. The default build therefore uses `swar`, and every check in the `Makefile` runs on both builds. If `archsimd` changes incompatibly, kernels can move to Go assembly behind the same `Classify` signature. No cgo is involved either way.

## Layout rules

The rules follow FracturedJson, and `DefaultOptions` uses its defaults: width 120, indent 4, and complexity limits of 2. As in FracturedJson's recursive table templates, a table column whose values are all containers gets a row shape of its own, so their members line up across rows too. When those nested shapes make the rows too wide, `columns` drops nesting levels, deepest first, until the rows fit (FracturedJson's `TableTemplate.TryToFit`), and compact arrays prune the same way to fit `MinCompactArrayRowItems` elements per line. We depart from FracturedJson in three places:

- **Member order is preserved.** FracturedJson rewrites table rows in column order and drops duplicate keys inside rows (`InlineTableRawObject` matches by name). We build a table only when every row already lists its keys in column order; otherwise the container falls back to another layout.
- **Commas sit right after values**, including in decimal-aligned number columns, and padding follows the comma. FracturedJson's default puts number commas after the padding.
- **Comments are not supported yet** (see the roadmap).

## Limits and failure modes

Every resource the input can drive has an explicit bound, and reaching one returns an error that names it. Each bound has a test that crosses it next to a control just under it (`harden_test.go`, `cmd/jsonfmt/main_test.go`), except memory, which the input-size bound limits indirectly. The package requires a 64-bit platform.

| Resource | Bound | At the bound |
| :--- | :--- | :--- |
| Input size | `MaxInputSize`, about 4 GiB (offsets are `uint32`); the CLI's `-max-size` defaults to 1 GiB | `ErrInputTooLarge`, naming the limit |
| Nesting depth | 10,000 levels, as in `encoding/json` | `*SyntaxError` |
| Options | each field in the range its comment documents (unexported constants such as `widthLimit`); `JSONFMT_KERNEL`, when set, must name an available kernel | `ErrInvalidOptions`, naming the field and its range, or listing the kernels |
| Indentation | stops growing at half of `Width` | deeper levels share one indentation |
| Output | `Options.MaxOutputRatio` times the input plus 1 MiB (`outputSlack`); 16 when the field is 0, so `Options` literals are bounded too; -1 for none | `ErrOutputTooLarge`, naming the ratio; `dst` is returned unchanged; the CLI says how to raise `-max-output-ratio` |
| Memory | one tape entry per JSON value, plus the output (the size per value is documented on `MaxInputSize`); an empty tape first reserves at most 4 bytes per input byte | documented only; callers bound it through the input size |
| Kept buffers | a `Formatter` keeps each buffer between documents only up to 64 MiB (`keptBufferSize`) | larger ones are dropped when `Append` returns |

The indentation cap exists because output growth was quadratic in nesting depth. Ten thousand nested arrays (20 KB) once produced 400 MB, since each of about 20,000 lines carried up to 40,000 spaces. With the cap, indentation grows linearly with input, and content keeps at least half of the line, so deep containers still lay out inline instead of cascading into one value per line. Linear is still large on hostile input (about Width/2 at the defaults). Key padding is not capped that way: an expanded object pads every key to its longest one when the widths differ by at most `MaxKeyPadding`, so a large setting lets N short keys and one long key of length L produce N times L bytes, quadratic in the input. Both are why the output bound is on by default.

The tape stores member counts in 20 bits, saturating. An early row writer sliced column assignments by that count, so rows of more than a million members (possible only with an enormous `Width`) silently lost their tail. Rows are now written from the members the shape recorded, and `Width` is bounded besides.

A 32 KiB scanner chunk may hold no structural byte at all, inside a long string or a run of whitespace. The first stage-2 reader assumed otherwise and crashed on any string longer than a chunk. `FuzzScanner`, which shifts its input across a chunk boundary, found the bug; `FuzzFormatOptions` now shifts inputs the same way.

If the fast path rejects input that the byte-at-a-time validator accepts, `Append` returns `ErrInternal` instead of a syntax error, and `FuzzSyntaxError` fails on it. A misbehaving SIMD kernel can be bypassed without rebuilding with `JSONFMT_KERNEL=swar`; an unknown name is an `ErrInvalidOptions` error listing the kernels.

The method `Append` may be given a `dst` that overlaps `src` (as in `Append(buf[:0], buf)`): it detects the overlap and formats into a buffer of its own first, since appending in place would overwrite input still being copied. A `Formatter` drops its references to the last document's input and output when `Append` returns.

The CLI's `-w` replaces a file by writing a synced temporary file next to it and swapping it in, then syncing the directory. It refuses, leaving the file untouched, when that would lose something: the file is not a regular file (a FIFO or device, refused before it is opened, since opening a FIFO waits for a writer), is not writable, has other hard links, changed after it was read (an editor saving meanwhile), or has an owner, setuid, setgid, or sticky bits, or extended attributes that cannot be carried over. The check for changes runs again at the swap: on Linux (amd64 and arm64) `renameat2(RENAME_EXCHANGE)` and on macOS `renameatx_np(RENAME_SWAP)` swap the files atomically, and if the file swapped out is no longer the one read, they swap them back and refuse. If that rollback swap fails, `writeFile` keeps the temporary path (which still holds the concurrently modified file) and names it in the error instead of unlinking it. Filesystems returning `ENOSYS`, `EINVAL`, `EOPNOTSUPP`, or `ENOTSUP` fall back to `renameChecked`. Elsewhere the check runs just before the rename, so a save in that instant can still be lost. Extended attributes, which include POSIX ACLs and SELinux labels, are copied on Linux only, because the `syscall` package exposes them nowhere else. A symbolic link is followed, so the link survives. With `-w`, the path `-` is rejected rather than taken as a file name.

The rest of the command follows `gofmt` and `bqfmt`: a directory argument is walked for `*.json` files (skipping names that start with a dot), `-d` prints unified diffs, `-check` exits with status 1 when a file's formatting differs, and every error exits with status 2.

The fuzz targets each check one layer against an independent reference: `FuzzKernels` (masks against a byte-at-a-time classifier), `FuzzScanner` (offsets against a byte-at-a-time state machine), `FuzzFormat` and `FuzzFormatOptions` (whole-formatter contract, including the line-width rule, against `encoding/json`), and `FuzzSyntaxError` (error positions). CI runs each for 30 seconds on amd64 and arm64; a nightly workflow runs each for 10 minutes. Thirty seconds is too short for some boundary cases (one took `FuzzFormatOptions` 78 seconds to find), so each crasher is committed under `testdata/fuzz`, where plain `go test` runs it.

## Roadmap

Each item lists what it changes in the code and what it is measured against.

### Stage 1 throughput

- **Carry-less multiply for prefix XOR.** Replace the six-shift `prefixXor` with `PCLMULQDQ` (amd64) or `PMULL` (arm64), both available as `Uint64x2.CarrylessMultiplyEven` in `archsimd`. Measure against the shift version in `BenchmarkStage1`; the register-file round trip may cancel the gain.
- **Unrolled flattening.** The method `Scanner.flatten` now sizes its output with one popcount and fills it in a loop without capacity checks, which helped dense documents in stage 1. The simdjson scheme, eight unconditional stores per step into a buffer with slack, remains to be tried.
- **Per-chunk bit pass (tried, dropped).** Running `structure` once per chunk, with the carried state in locals instead of in the `Scanner`, cut stage-1 instructions on every benchmark document but measured no faster. The loop then holds more values than amd64 has general registers, so it spills on every block. The per-block call stays.
- **Fused versus split classification.** The kernel `Classify` currently fills a mask array before the bit pass reads it. A fused per-block loop avoids the 48-byte-per-block store and reload but needs the kernel inlined into the bit pass. Both variants should be benchmarked before choosing.

### AVX-512 (GCP C3, C3D, C4, C4D, N4 hosts)

AVX-512 targets Intel Sapphire, Emerald, and Granite Rapids, AMD Zen 4 (256-bit datapath, double-pumped), and Zen 5 (full 512-bit datapath). AMD Zen 6 is treated as Zen 5 until measured. The plan below changes the architecture in one place:

- A `classifyAVX512` kernel uses one `Uint8x64` load per block, `Mask8x64.ToBits` for each class, and `VPERMB` or `VPSHUFB` lookups. It slots into the existing `Classify` boundary.
- With AVX-512 VBMI2 (Ice Lake and later, Zen 4 and later), `VPCOMPRESSB` (`Uint8x64.Compress` in `archsimd`) can replace the scalar `flatten`. Flattening would then move into the kernel, so the boundary gains an optional `ClassifyAndFlatten` per architecture. The shared bit pass keeps its role, and `flatten` becomes the portable implementation of that hook.
- The AVX2 kernel keeps working on those hosts, so this item is purely additive. Zen 4's double-pumped AVX-512 may not beat AVX2 at all; a kernel ships only where it wins on the target machine.

### arm64 (Apple M4, AWS Graviton)

- Hardware verification on Apple M4 (`Mac16,10`, 4 P-cores + 6 E-cores, `darwin/arm64`): cross-compiled test suites (`internal/scan`, root, and `cmd/jsonfmt` across default, `GOEXPERIMENT=simd`, and `GOEXPERIMENT=simd,nojsonv2` builds) passed on hardware. On macOS without Linux `taskset`, run interleaved binaries built with `GOEXPERIMENT=simd go test -c` (`-test.run '^$' -test.bench '^Benchmark(Format|Stage1|Classify)$' -test.count 6`), record `sysctl hw`, and compare with `benchstat`.
- The `TBL` and pairwise-add kernel replaced the first version's direct compares and `UZP`-only movemask, cutting its loop from about 470 instructions per 64-byte block to 125 (static counts from the disassembly). Computing the control-byte class as `b < 0x20`, which reuses the `0x20` constant, freed the vector register whose spill the loop reloaded every block, and each mask pair now goes out in one vector store through `unsafe` (`pair_arm64.go`, which checks each pair's adjacency at compile time). The loop went from 120 instructions plus 5 `NOP` inline marks to 112 plus 8, with no stack access. An interleaved 6-round A/B on the Apple M4 measured the paired-store kernel at 11.50 GiB/s on `BenchmarkClassify/neon` (+6.71% over the previous kernel, `p=0.002`), flat on `BenchmarkStage1/neon` (3.49 GiB/s geomean), and +21.5% on `BenchmarkFormat` over SWAR (468.1 MiB/s vs. 385.2 MiB/s geomean). The four quarter loads still do not pair into `LDP` (the compiler pairs only 64- and 32-bit loads).
- `archsimd` has no 8-bit `ADDP` or `SHRN`, which the usual NEON movemask sequences use; compare them if it gains them.
- Apple M4 has no SVE. Graviton 3 and 4 have 128- or 256-bit SVE, which `archsimd` does not target, so NEON remains the arm64 kernel.

### Stage 2 and layout

- **UTF-8 validation in stage 1.** For non-ASCII documents, a string's width is its rune count, which decodes rune by rune; exact widths on invalid UTF-8 (each stray byte counts as one) made string-dense non-ASCII documents about 30% slower than the earlier continuation-byte count. Removing the heap copy inside `utf8.RuneCount` did not recover it: a pinned A/B against a continuation-byte count still measured the text documents about 30% slower, for about 2% more instructions, so the cost lies in the decoder's branches rather than in extra work. For valid UTF-8 the continuation-byte count is exact, so validating UTF-8 per block in stage 1 (the simdjson lookup method, with `VPSHUFB` or `TBL`) would let valid documents, the common case, use it again, and only invalid ones pay for decoding.
- **Number metadata on the tape.** Decimal alignment re-reads each number's text to find its point and exponent, twice per number; `scanNumber` already knows both and could record them in the scalar's unused `info` bits.

### Features

- JSONC comments and trailing commas, following FracturedJson's `CommentPolicy`.
- Opt-in transforms from jsonhumanifier: key order agreed across sibling objects at the same path, and inferred array sort keys. These change the document's member order, so they stay off by default and live outside the whitespace-only invariant.
- NDJSON streams, and a streaming mode that bounds memory for inputs above the CLI's `-max-size`.
