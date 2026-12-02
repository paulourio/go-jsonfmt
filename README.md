# go-jsonfmt

A JSON formatter for people to read, written for throughput. Output keeps every value, literal spelling, and member order of the input; only whitespace changes. Layout follows [FracturedJson](https://github.com/j-brooke/FracturedJson): short containers stay on one line, long number lists pack into aligned columns, and arrays of similar objects become tables.

```
$ echo '{"people":[{"id":1,"name":"Bob","email":"bob@example.com"},{"id":22,"name":"Carol"}],"scores":[1.5,22.25,3]}' | jsonfmt -width 72
{
    "people": [
        {"id":  1, "name": "Bob",   "email": "bob@example.com"},
        {"id": 22, "name": "Carol"                            }
    ],
    "scores": [1.5, 22.25, 3]
}
```

## Install

```
GOEXPERIMENT=simd go install github.com/paulourio/go-jsonfmt/cmd/jsonfmt@latest
```

The command requires Go 1.27 and a 64-bit platform, and no cgo. With `GOEXPERIMENT=simd` the scanner uses AVX2 on amd64 and NEON on arm64. Without that experiment it falls back to portable SWAR code that produces identical output.

## Use

```
jsonfmt [flags] [path ...]
```

The command behaves like `gofmt`. With no paths, `jsonfmt` reads standard input; a directory is walked for `*.json` files, skipping names that start with a dot. The flag `-w` rewrites files in place, `-l` lists the files whose formatting differs, `-d` prints unified diffs, and `-check` exits with status 1 when any file's formatting differs. Errors exit with status 2. Layout flags (`-width`, `-indent`, `-inline`, `-compact`, `-compact-min`, `-table`, `-align`, `-split-array`) mirror the fields of `jsonfmt.Options`; `jsonfmt -h` lists them with their defaults. Inputs over `-max-size` (1 GiB by default) are refused, and so is output beyond `-max-output-ratio` times the input plus 1 MiB (16 by default, -1 for no limit); both errors name the limit and how to raise it.

The flag `-w` rewrites a file atomically and refuses, leaving it untouched, when that would lose something: a FIFO or other non-regular file, a read-only file, a file with other hard links, or a file that changed while it was being formatted. On Linux it also carries extended attributes over, POSIX ACLs included, and refuses when one cannot be kept; on other systems extended attributes are not preserved. The environment variable `JSONFMT_KERNEL` selects the stage-1 scanner (`scalar`, `swar`, `avx2` or `neon`) for diagnosis, in the command and in the library alike: `JSONFMT_KERNEL=swar` bypasses a suspect SIMD kernel without a rebuild. Every kernel produces identical output.

From Go, call `jsonfmt.Format(src, jsonfmt.DefaultOptions())`, or reuse a `jsonfmt.Formatter` to keep its buffers between documents; a reused Formatter allocates nothing per document. Each document's output is bounded to 16 times its input plus 1 MiB (`Options.MaxOutputRatio`, also when the field is left 0; -1 removes the bound), because hostile input can expand many times over even with indentation capped.

## Benchmarks

On a single core with `GOEXPERIMENT=simd`, `go-jsonfmt` formats typical real-world JSON at **800–900 MiB/s** (under 1 ms for a 617 KiB API response, about 2 ms for a 1.65 MiB catalog) and makes **zero allocations per document** when reusing a `Formatter`.

| Document | Intel i9-13900K (AVX2) | Apple M4 (NEON) |
| :--- | :--- | :--- |
| Twitter API response (`twitter.json`, 617 KiB) | 0.74 ms (816 MiB/s) | 0.67 ms (904 MiB/s) |
| Event catalog (`citm_catalog.json`, 1.65 MiB) | 2.1 ms (779 MiB/s) | 1.8 ms (897 MiB/s) |
| Long text with escapes (4 MiB, synthetic) | 6.6 ms (607 MiB/s) | 5.6 ms (718 MiB/s) |
| Object records formatted as tables (4 MiB, synthetic) | 13.0 ms (307 MiB/s) | 12.3 ms (325 MiB/s) |
| Dense number arrays (4 MiB, synthetic) | 30.2 ms (132 MiB/s) | 23.7 ms (169 MiB/s) |

### Comparison with Go 1.27 `encoding/json/v2`

Time to format 1 MiB minified documents on one core of an Intel i9-13900K (lower time is faster):

| 1 MiB document | `go-jsonfmt` (AVX2) | `json/v2` (`AppendFormat`) | `json/v2` (no dup-key check) | `json/v2.Marshal` |
| :--- | :--- | :--- | :--- | :--- |
| Flat object of key-value pairs | 1.4 ms (696 MiB/s) | 5.1 ms (195 MiB/s) | 1.3 ms (777 MiB/s) | 6.7 ms (149 MiB/s) |
| Object of scalar arrays | 5.1 ms (197 MiB/s) | 3.3 ms (303 MiB/s) | 2.6 ms (389 MiB/s) | 17.4 ms (58 MiB/s) |
| Nested arrays of structs | 4.7 ms (214 MiB/s) | 3.2 ms (312 MiB/s) | 2.7 ms (367 MiB/s) | 5.6 ms (178 MiB/s) |
| Structs with embedded JSON strings | 0.53 ms (1.85 GiB/s) | 1.14 ms (878 MiB/s) | 1.11 ms (902 MiB/s) | 1.67 ms (603 MiB/s) |
| Structs with Unicode text | 4.7 ms (211 MiB/s) | 3.3 ms (301 MiB/s) | 2.9 ms (344 MiB/s) | 5.3 ms (189 MiB/s) |
| **Average (all 10 shapes, min + indented)** | **2.5 ms (497 MiB/s)** | **3.0 ms (407 MiB/s)** | **2.1 ms (596 MiB/s)** | **5.7 ms (217 MiB/s)** |

- `json/v2` (`jsontext.AppendFormat`) puts every value on its own line and checks duplicate keys and UTF-8, whereas `go-jsonfmt` is **1.2× faster** overall (3.6× faster on flat objects) while making **0 allocations per document**.
- With duplicate-key checking off (`AllowDuplicateNames(true)`, matching Go 1.27's `encoding/json.Indent`), `json/v2` is ~20% faster on average because it makes no layout decisions, but produces **22% larger output** (up to 36% larger on nested structs). On string-heavy payloads, `go-jsonfmt` is **2.1× faster** because SIMD skips across strings.
- Compared to classic Go `encoding/json.Indent` (v1), `go-jsonfmt` is **1.9× faster** overall (2.5 ms vs. 4.6 ms). Without `GOEXPERIMENT=simd`, the portable fallback is 20–30% slower (for `twitter.json`: 546 MiB/s on i9-13900K, 659 MiB/s on Apple M4) and produces identical output.

Full `benchstat` tables, stage-1 kernel numbers, and methodology are in [docs/benchmarks.md](docs/benchmarks.md) and [docs/compare.md](docs/compare.md).

## Compatibility

The Go API follows semantic versioning. The output is part of that contract, because `jsonfmt -check` and similar tools compare it byte for byte. A patch release never changes the output for given options. A minor release may change a layout and lists every such change in its release notes, so that a project can reformat its files in one commit. A new `Options` field keeps the earlier output at its zero value, except for safety bounds such as `MaxOutputRatio`, where zero selects the default.

Widths count Unicode code points, so wide CJK characters and emoji count as one column each, and tables of such text line up in code points rather than on screen. The kernel names in `JSONFMT_KERNEL` are a diagnostic aid, not part of the API.

## Develop

The target `make check` runs lint, tests, arm64 link checks, and the AVX2 kernel's instruction check on the default and SIMD builds, plus tests and lint against the classic v1 `encoding/json` (`GOEXPERIMENT=simd,nojsonv2`). Fuzzing (`make fuzz`) compares the formatter with `encoding/json` on random input. The benchmark targets (`make bench`, `make compare`) are Linux-only. [docs/design.md](docs/design.md) describes the pipeline and roadmap, and [docs/benchmarks.md](docs/benchmarks.md) and [docs/compare.md](docs/compare.md) hold measured throughput.
