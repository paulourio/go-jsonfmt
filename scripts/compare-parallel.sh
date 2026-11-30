#!/bin/sh
# Parallel variant of compare.sh: shards the documents across idle physical
# P-cores, one logical CPU per core (pass one CPU per physical core and leave
# SMT siblings idle). Every implementation of a document runs on that
# document's core, interleaved per round, so per-document A/B ratios keep an
# identical CPU set. Absolute throughput is lower than in a single-core run
# (all-core turbo, shared L3 and ring), so never mix the two kinds of run in
# one table; scripts/comparereport.sh labels parallel runs.
# Usage: scripts/compare-parallel.sh OUTDIR [N | "CPU CPU ..."]
#   N (default 5) asks scripts/idlecpu.sh for N idle physical cores.
set -eu
. scripts/rounds.sh
dest=${1:?usage: scripts/compare-parallel.sh OUTDIR [N | "CPU CPU ..."]}
arg=${2:-5}
case $arg in
*" "*) cpus=$arg ;;
*) cpus=$(scripts/idlecpu.sh "$arg") ;;
esac
bin=dist/compare-parallel
out=$(new_results) # replaces OUTDIR once the run succeeds
mkdir -p "$bin"
GOEXPERIMENT=simd,nojsonv2 go test -c -o "$bin/compare-v1.test" .
GOEXPERIMENT=simd,jsonv2 go test -c -o "$bin/compare-v2.test" .
"$bin/compare-v1.test" -test.run '^TestShapes$' -shapes "$out/shapes.txt" > /dev/null
record_env "$out" "$cpus (parallel, one document shard per CPU)"

# Document names come from the benchmark itself (one quick iteration each),
# so this script never repeats the list in compare_test.go.
docs=$("$bin/compare-v1.test" -test.run '^$' -test.bench '^BenchmarkCompareStage1$' -test.benchtime 1x |
	sed -n 's|^BenchmarkCompareStage1/doc=\([^/]*\)/.*|\1|p' | uniq)

# Assign documents to CPUs round-robin.
n=$(echo "$cpus" | wc -w)
i=0
: > "$out/shards.txt"
for doc in $docs; do
	cpu=$(echo "$cpus" | tr -s ' ' '\n' | sed -n "$((i % n + 1))p")
	echo "$doc $cpu" >> "$out/shards.txt"
	i=$((i + 1))
done

scripts/cpuload.sh > "$out/load-before.txt"
for cpu in $cpus; do
	(
		mine=$(awk -v c="$cpu" '$2 == c { print $1 }' "$out/shards.txt")
		i=0
		while [ "$i" -lt "$ROUNDS" ]; do
			i=$((i + 1))
			for doc in $mine; do
				for b in v1 v2; do
					taskset -c "$cpu" "$bin/compare-$b.test" -test.run '^$' \
						-test.bench "^BenchmarkCompare\$/^doc=$doc\$" -test.benchtime "$BENCHTIME" >> "$out/compare-cpu$cpu.txt"
				done
				taskset -c "$cpu" "$bin/compare-v1.test" -test.run '^$' \
					-test.bench "^BenchmarkCompareStage1\$/^doc=$doc\$" -test.benchtime "$BENCHTIME" >> "$out/stage1-cpu$cpu.txt"
			done
		done
	) &
done
wait
scripts/cpuload.sh > "$out/load-after.txt"
cat "$out"/compare-cpu*.txt > "$out/compare.txt"
cat "$out"/stage1-cpu*.txt > "$out/compare-stage1.txt"
rm -f -- "$out"/compare-cpu*.txt "$out"/stage1-cpu*.txt
commit_results "$out" "$dest"
