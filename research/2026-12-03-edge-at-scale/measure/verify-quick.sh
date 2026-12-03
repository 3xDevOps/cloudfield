#!/bin/sh
# Verifier's short runs: fsync of /tmp and /dev/shm, which store calls of a
# re-enrollment reach the disk, sign-in at 100,000 accounts.
set -u
here=$(cd "$(dirname "$0")" && pwd)
V="$here/out/verify"
E=/tmp/edgescale-verify/edgescale
mkdir -p "$V"
python3 -I "$here/fsync.py" /tmp /dev/shm >>"$V/fsync.jsonl"
$E writes -n 100 -data-root /tmp -out "$V" >/dev/null
$E writes -n 100 -data-root /dev/shm -out "$V" >/dev/null
$E signin -accounts 100000 -runs 2 -out "$V" >/dev/null
python3 -I "$here/fsync.py" /tmp /dev/shm >>"$V/fsync.jsonl"
