#!/bin/sh
# Pinned comparison on ~1 MiB documents. The jsonv2 experiment, on by default
# since Go 1.27, swaps encoding/json's v1 scanner for the v2 engine, so the
# comparison needs two binaries; each round runs both on the same core.
#   compare-v1.test  (GOEXPERIMENT=simd,nojsonv2): classic jsonv1, ours scalar/swar/simd
#   compare-v2.test  (GOEXPERIMENT=simd,jsonv2):   jsonv2, jsonv2-dupok, jsonv1-on-v2,
#                                                  jsonv2-marshal, simd-v2build (control)
# Results (text only) replace OUTDIR once the run succeeds; binaries go to
# dist/compare.
# Usage: scripts/compare.sh OUTDIR [CPU]   (CPU defaults to scripts/idlecpu.sh)
set -eu
. scripts/rounds.sh
dest=${1:?usage: scripts/compare.sh OUTDIR [CPU]}
cpu=${2:-$(scripts/idlecpu.sh)}
bin=dist/compare
out=$(new_results)
mkdir -p "$bin"
GOEXPERIMENT=simd,nojsonv2 go test -c -o "$bin/compare-v1.test" .
GOEXPERIMENT=simd,jsonv2 go test -c -o "$bin/compare-v2.test" .
"$bin/compare-v1.test" -test.run '^TestShapes$' -shapes "$out/shapes.txt" > /dev/null
record_env "$out" "$cpu"
scripts/cpuload.sh > "$out/load-before.txt"
round() {
	for b in v1 v2; do
		taskset -c "$cpu" "$bin/compare-$b.test" -test.run '^$' -test.bench '^BenchmarkCompare$' \
			-test.benchtime "$BENCHTIME" >> "$out/compare.txt"
	done
	taskset -c "$cpu" "$bin/compare-v1.test" -test.run '^$' -test.bench '^BenchmarkCompareStage1$' \
		-test.benchtime "$BENCHTIME" >> "$out/compare-stage1.txt"
}
run_rounds "$out" "$cpu" round
scripts/cpuload.sh > "$out/load-after.txt"
commit_results "$out" "$dest"
