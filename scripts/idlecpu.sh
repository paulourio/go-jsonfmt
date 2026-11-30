#!/bin/sh
# Prints N logical CPUs (default 1), one per idle physical core, for pinned
# benchmarks: a physical core qualifies when every one of its online logical
# CPUs was under 10% busy over a 2 s window. Only cores of the fastest class
# qualify (max MHz within 10% of the fastest core's, so P-cores on hybrid
# CPUs; VMs that report no MHz form one class), so that no run silently
# lands on, or mixes in, slower cores. Faster cores come first; core 0, which
# usually carries system load, is used last. Exits 1, naming the top
# consumers, when fewer than N cores qualify or when CPU pressure (PSI some
# avg10) exceeds 5. Linux only.
# Usage: scripts/idlecpu.sh [N]
set -eu
want=${1:-1}
snap() { grep '^cpu[0-9]' /proc/stat; }
a=$(snap); sleep 2; b=$(snap)
busy=$(printf '%s\n%s\n' "$a" "$b" | awk '
	{ idle = $5 + $6; tot = 0; for (i = 2; i <= NF; i++) tot += $i
	  id = substr($1, 4)
	  if (id in T) { dt = tot - T[id]; printf "%s %.1f\n", id, (dt > 0 ? 100 * (dt - (idle - I[id])) / dt : 0) }
	  else { T[id] = tot; I[id] = idle } }')
pressure=$(awk '/^some/ { sub("avg10=", "", $2); print $2 }' /proc/pressure/cpu 2>/dev/null || echo 0)
# lscpu -e: CPU CORE ONLINE MAXMHZ, one line per logical CPU.
pick=$(lscpu -e=CPU,CORE,ONLINE,MAXMHZ | awk -v busy="$busy" -v want="$want" '
	BEGIN { n = split(busy, b, "\n"); for (i = 1; i <= n; i++) { split(b[i], f, " "); load[f[1]] = f[2] } }
	NR > 1 && $3 == "yes" {
		if (!($2 in first)) { first[$2] = $1; mhz[$2] = $4 + 0; cores[++nc] = $2; top = (mhz[$2] > top ? mhz[$2] : top) }
		if (load[$1] + 0 >= 10) bad[$2] = 1
	}
	END {
		for (i = 1; i <= nc; i++) { c = cores[i]; if (!(c in bad) && mhz[c] >= 0.9 * top) ok[++no] = c }
		for (i = 1; i <= no; i++) for (j = i + 1; j <= no; j++) {   # sort: core 0 last, then by MHz
			ki = (ok[i] == 0 ? -1 : mhz[ok[i]]); kj = (ok[j] == 0 ? -1 : mhz[ok[j]])
			if (kj > ki) { t = ok[i]; ok[i] = ok[j]; ok[j] = t } }
		for (i = 1; i <= no && i <= want; i++) printf "%s%s", (i > 1 ? " " : ""), first[ok[i]]
		print ""; exit (no < want ? 1 : 0) }') || status=$?
if [ "${status:-0}" -ne 0 ] || awk -v p="$pressure" 'BEGIN { exit !(p > 5) }'; then
	echo "no $want idle physical core(s) of the fastest class (CPU pressure avg10=$pressure); top consumers:" >&2
	ps -eo pid,pcpu,psr,comm --sort=-pcpu | sed -n 2,8p >&2
	exit 1
fi
echo "$pick"
