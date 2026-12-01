#!/bin/sh
# Shared by scripts/benchreport.sh and scripts/comparereport.sh, which source
# it, so that both reports print raw output and their environment the same
# way. Neither needs Linux: they only read a results directory.

# block CMD... prints CMD's output as a fenced code block, without the
# goos, goarch and pkg lines that benchstat repeats in every table.
block() { printf '```\n'; "$@" | sed '/^goos:/d;/^goarch:/d;/^pkg:/d'; printf '```\n'; }

# environment DIR prints the Environment section from the files that
# record_env (scripts/rounds.sh) and scripts/cpuload.sh wrote to DIR.
environment() {
	printf '## Environment\n\n'
	printf -- '- CPU: %s\n' "$(cat "$1/cpu-model.txt")"
	printf -- '- Pinned logical CPU: %s\n' "$(cat "$1/cpu.txt")"
	printf -- '- Go: %s, %s\n' "$(cut -d' ' -f3- "$1/go-version.txt")" "$(cat "$1/build-env.txt")"
	printf -- '- CPU pressure before and after: `%s`, `%s`\n' \
		"$(grep '^some' "$1/load-before.txt")" "$(grep '^some' "$1/load-after.txt")"
	if [ -s "$1/rounds.txt" ]; then
		printf -- '- Rounds: %s\n' "$(wc -l < "$1/rounds.txt" | tr -d ' ')"
	elif [ -s "$1/rounds-count.txt" ]; then
		printf -- '- Rounds: %s\n' "$(cat "$1/rounds-count.txt")"
	fi
	printf '\nPer-CPU busy share over 2 s before the run:\n\n'
	block sed '/^$/q' "$1/load-before.txt"
	if [ -s "$1/rounds.txt" ]; then
		printf '\nLoad of the pinned core after every round:\n\n'
		block cat "$1/rounds.txt"
	fi
}
