#!/bin/sh
# Pinned A/B benchmark run: the default (SWAR) build against GOEXPERIMENT=simd,
# interleaved on one idle physical core, plus encoding/json.Indent and the
# stage-1 kernels. Results (text only) replace OUTDIR once the run succeeds;
# binaries go to dist/bench.
# Usage: scripts/bench.sh OUTDIR [CPU]   (CPU defaults to scripts/idlecpu.sh)
set -eu
. scripts/rounds.sh
dest=${1:?usage: scripts/bench.sh OUTDIR [CPU]}
cpu=${2:-$(scripts/idlecpu.sh)}
bin=dist/bench
out=$(new_results)
mkdir -p "$bin"
GOEXPERIMENT=simd go test -c -o "$bin/simd.test" .
go test -c -o "$bin/swar.test" .
record_env "$out" "$cpu"
scripts/cpuload.sh > "$out/load-before.txt"
round() {
	for v in simd swar; do
		taskset -c "$cpu" "$bin/$v.test" -test.run '^$' -test.bench '^BenchmarkFormat$' -test.benchtime "$BENCHTIME" >> "$out/format-$v.txt"
	done
	taskset -c "$cpu" "$bin/simd.test" -test.run '^$' -test.bench '^BenchmarkStdlibIndent$' -test.benchtime "$BENCHTIME" >> "$out/stdlib-indent.txt"
}
run_rounds "$out" "$cpu" round
taskset -c "$cpu" "$bin/simd.test" -test.run '^$' -test.bench '^Benchmark(Classify|Stage1)$' \
	-test.benchtime "$BENCHTIME" -test.count "$ROUNDS" > "$out/stage1.txt"
scripts/cpuload.sh > "$out/load-after.txt"
commit_results "$out" "$dest"
