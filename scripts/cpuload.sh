#!/bin/sh
# Per-logical-CPU busy share over a 2 s window. Prints the shares eight to a
# line, then CPU pressure and the top consumers. With -busy, prints only
# "N PCT" lines, one per logical CPU, for the other scripts. Linux only.
# Usage: scripts/cpuload.sh [-busy]
set -eu
snap() { grep '^cpu[0-9]' /proc/stat; }
a=$(snap); sleep 2; b=$(snap)
busy=$(printf '%s\n%s\n' "$a" "$b" | awk '
	{ idle = $5 + $6; tot = 0; for (i = 2; i <= NF; i++) tot += $i
	  id = substr($1, 4)
	  if (id in T) { dt = tot - T[id]; printf "%s %.1f\n", id, (dt > 0 ? 100 * (dt - (idle - I[id])) / dt : 0) }
	  else { T[id] = tot; I[id] = idle } }' | sort -n)
if [ "${1:-}" = -busy ]; then
	echo "$busy"
	exit
fi
echo "$busy" | awk '{ printf "cpu%s %5.1f%%\n", $1, $2 }' | paste - - - - - - - -
echo; cat /proc/pressure/cpu
echo; ps -eo pid,pcpu,psr,comm --sort=-pcpu | head -8
