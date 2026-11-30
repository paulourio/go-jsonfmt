#!/bin/sh
# Per-logical-CPU busy % over a 2 s window, CPU pressure, and top consumers.
snap() { grep '^cpu[0-9]' /proc/stat; }
a=$(snap); sleep 2; b=$(snap)
printf '%s\n%s\n' "$a" "$b" | awk '
  { idle=$5+$6; tot=0; for(i=2;i<=NF;i++) tot+=$i
    if ($1 in T) { dt=tot-T[$1]; di=idle-I[$1]; printf "%s %5.1f%%\n", $1, (dt>0?100*(dt-di)/dt:0) }
    else { T[$1]=tot; I[$1]=idle } }' | sort -V | paste - - - - - - - -
echo; cat /proc/pressure/cpu
echo; ps -eo pid,pcpu,psr,comm --sort=-pcpu | head -8
