#!/bin/sh
# Verifier's spot checks, run alone: idle memory at 5,000 servers and plain
# CPU per GiB with 32 KiB writes on one core, as batch-cpu.sh runs them.
set -u
here=$(cd "$(dirname "$0")" && pwd)
V="$here/out/verify"
E="taskset -c 1-5 /tmp/edgescale-verify/edgescale"
shm="-data-root /dev/shm"
$E idle -name v-idle-5000 -steps 5000 -runs 1 $shm -out "$V" >/dev/null 2>>"$V/spot.log" || echo "FAILED idle" >>"$V/spot.log"
$E cpu -name v-cpu-plain-1core -procs 1 -cpus 0 -conns 8 -gib 8 -runs 1 $shm -out "$V" >/dev/null 2>>"$V/spot.log" || echo "FAILED cpu" >>"$V/spot.log"
echo done >>"$V/spot.log"
