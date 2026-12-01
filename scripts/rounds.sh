#!/bin/sh
# Shared by the benchmark scripts, which are Linux-only: they pin with
# taskset, read /proc/stat and /proc/pressure/cpu, and map cores with lscpu.
# On macOS, build the test binary and run it unpinned, recording `sysctl hw`;
# docs/design.md says how.

for tool in taskset lscpu; do
	command -v "$tool" > /dev/null || { echo "$0: needs $tool (Linux only)" >&2; exit 1; }
done
[ -r /proc/pressure/cpu ] || { echo "$0: needs /proc/pressure/cpu (Linux only)" >&2; exit 1; }

# Every report states these, so they are set once, here.
ROUNDS=6
BENCHTIME=0.5s

# Benchmarks build at GOAMD64=v3 on amd64, like release builds, unless overridden.
if [ "$(go env GOARCH)" = amd64 ]; then
	export GOAMD64="${GOAMD64:-v3}"
fi

# run_rounds OUT CPU CMD... runs CMD ROUNDS times and appends one load sample
# per round to OUT/rounds.txt (PSI and the busy share of every CPU of the
# pinned core), so contaminated rounds can be spotted and dropped.
run_rounds() {
	_rr_out=$1 _rr_cpu=$2
	shift 2
	_rr_core=$(lscpu -e=CPU,CORE | awk -v c="$_rr_cpu" '$1 == c { print $2 }')
	_rr_sib=$(lscpu -e=CPU,CORE,ONLINE | awk -v k="$_rr_core" '$2 == k && $3 == "yes" { printf "cpu%s ", $1 }')
	_rr_i=1
	while [ "$_rr_i" -le "$ROUNDS" ]; do
		"$@"
		_rr_load=$(scripts/cpuload.sh -busy | awk -v s="$_rr_sib" 'BEGIN { split(s, w, " "); for (k in w) want[w[k]] = 1 }
			(("cpu" $1) in want) { printf "cpu%s=%s%% ", $1, $2 }')
		echo "round $_rr_i: $(grep '^some' /proc/pressure/cpu) | $_rr_load" >> "$_rr_out/rounds.txt"
		_rr_i=$((_rr_i + 1))
	done
}

# record_env OUT CPU writes the toolchain and CPU facts the reports print.
record_env() {
	go version > "$1/go-version.txt"
	if [ "$(go env GOARCH)" = amd64 ]; then
		echo "GOAMD64=$GOAMD64" > "$1/build-env.txt"
	else
		echo "GOARCH=$(go env GOARCH)" > "$1/build-env.txt"
	fi
	echo "$2" > "$1/cpu.txt"
	echo "$ROUNDS" > "$1/rounds-count.txt"
	lscpu | grep -m1 'Model name' | sed 's/.*: *//' > "$1/cpu-model.txt"
}

# new_results prints a fresh, empty directory (under the git-ignored dist/)
# for one run's results. The committed results are replaced only by
# commit_results, once the run has succeeded, so an interrupted or failed run
# leaves them intact and two runs never mix.
new_results() {
	mkdir -p dist
	mktemp -d dist/results.XXXXXX
}

# commit_results NEW OUT replaces the directory OUT with NEW.
commit_results() {
	if [ -d "$2" ]; then
		_cr_old=$(mktemp -d dist/old-results.XXXXXX)
		mv -- "$2" "$_cr_old/"
		mv -- "$1" "$2"
		rm -rf -- "${_cr_old:?}"
	else
		mkdir -p "$(dirname "$2")"
		mv -- "$1" "$2"
	fi
}
