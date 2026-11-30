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

The command behaves like `gofmt`. With no paths, `jsonfmt` reads standard input; a directory is walked for `*.json` files, skipping names that start with a dot. The flag `-w` rewrites files in place, `-l` lists the files whose formatting differs, `-d` prints unified diffs, and `-check` exits with status 1 when any file's formatting differs. Errors exit with status 2. Layout flags (`-width`, `-indent`, `-inline`, `-compact`, `-compact-min`, `-table`, `-align`) mirror the fields of `jsonfmt.Options`; `jsonfmt -h` lists them with their defaults. Inputs over `-max-size` (1 GiB by default) are refused, and so is output beyond `-max-output-ratio` times the input plus 1 MiB (16 by default, -1 for no limit); both errors name the limit and how to raise it. Formatting needs about 16 bytes of memory per JSON value besides the output.

The flag `-w` rewrites a file atomically and refuses, leaving it untouched, when that would lose something: a FIFO or other non-regular file, a read-only file, a file with other hard links, or a file that changed while it was being formatted. On Linux it also carries extended attributes over, POSIX ACLs included, and refuses when one cannot be kept; on other systems extended attributes are not preserved. The environment variable `JSONFMT_KERNEL` selects the stage-1 scanner (`scalar`, `swar`, `avx2` or `neon`) for diagnosis, in the command and in the library alike: `JSONFMT_KERNEL=swar` bypasses a suspect SIMD kernel without a rebuild. Every kernel produces identical output.

From Go, call `jsonfmt.Format(src, jsonfmt.DefaultOptions())`, or reuse a `jsonfmt.Formatter` to keep its buffers between documents; a reused Formatter allocates nothing per document. Each document's output is bounded to 16 times its input plus 1 MiB (`Options.MaxOutputRatio`, also when the field is left 0; -1 removes the bound), because hostile input can expand many times over even with indentation capped.

## Compatibility

The Go API follows semantic versioning. The output is part of that contract, because `jsonfmt -check` and similar tools compare it byte for byte. A patch release never changes the output for given options. A minor release may change a layout and lists every such change in its release notes, so that a project can reformat its files in one commit. A new `Options` field keeps the earlier output at its zero value, except for safety bounds such as `MaxOutputRatio`, where zero selects the default.

Widths count Unicode code points, so wide CJK characters and emoji count as one column each, and tables of such text line up in code points rather than on screen. The kernel names in `JSONFMT_KERNEL` are a diagnostic aid, not part of the API.

## Develop

The target `make check` runs lint, tests, arm64 link checks, and the AVX2 kernel's instruction check on the default and SIMD builds, plus tests and lint against the classic v1 `encoding/json` (`GOEXPERIMENT=simd,nojsonv2`). Fuzzing (`make fuzz`) compares the formatter with `encoding/json` on random input. The benchmark targets (`make bench`, `make compare`) are Linux-only. [docs/design.md](docs/design.md) describes the pipeline and roadmap, and [docs/benchmarks.md](docs/benchmarks.md) and [docs/compare.md](docs/compare.md) hold measured throughput.
