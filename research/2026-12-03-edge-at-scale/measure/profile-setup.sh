#!/bin/sh
# Where the edge's CPU goes per connection set-up when edge.db is on ext4:
# a CPU profile of the edge child during `setup -conc 1`, as pprof's top.
set -eu
here=$(cd "$(dirname "$0")" && pwd)
cd "$here"
go build -tags edgescale -o /tmp/edgescale-bin/edgescale-prof .
export EDGESCALE_CPUPROFILE=/tmp/edgescale-logs/setup-ext4.pprof EDGESCALE_CPUPROFILE_SECONDS=30
taskset -c 1-5 /tmp/edgescale-bin/edgescale-prof setup -name setup-ext4-profiled -n 1000 -conc 1 -runs 1 -out "$here/out" >/dev/null
unset EDGESCALE_CPUPROFILE
go tool pprof -top -nodecount 35 /tmp/edgescale-bin/edgescale-prof /tmp/edgescale-logs/setup-ext4.pprof >"$here/out/setup-ext4-profiled.pprof-top.txt" 2>&1
go tool pprof -top -cum -nodecount 45 /tmp/edgescale-bin/edgescale-prof /tmp/edgescale-logs/setup-ext4.pprof >"$here/out/setup-ext4-profiled.pprof-cum.txt" 2>&1
