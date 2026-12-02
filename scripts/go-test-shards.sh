#!/bin/sh
# Run one test binary's tests in several processes at the same time, each
# top-level test in exactly one of them, and fail when any process fails.
#
# usage: go test -exec 'sh /path/to/go-test-shards.sh <processes>' ...
# go test then calls: go-test-shards.sh <processes> <test binary> [test flags...]
#
# A test binary runs its tests one after another unless they call
# t.Parallel. Tests that mostly wait on containers or timers then take the
# sum of their times on a mostly idle host. Here the binary's own -test.list
# names the tests its -test.run pattern selects, so a new test runs without
# being added anywhere, and test i of that list goes to process i modulo
# <processes>. Each process gets every flag go test passed and a -test.run
# that names its tests, so a -test.run pattern that selects subtests is not
# supported. Every process's output is printed whole after all have
# finished, under its number and how long it ran, failures last. A binary
# with fewer than two selected tests runs as go test would run it.
set -eu

[ "$#" -ge 2 ] || { echo "usage: go-test-shards.sh <processes> <test binary> [test flags...]" >&2; exit 2; }
shards=$1
binary=$2
shift 2
[ "$shards" -ge 1 ] 2>/dev/null || { echo "go-test-shards: $shards is not a number of processes" >&2; exit 2; }

run=.
for flag in "$@"; do
	case $flag in -test.run=*) run=${flag#-test.run=} ;; esac
done

dir=$(mktemp -d "${TMPDIR:-/tmp}/go-test-shards.XXXXXX")
trap 'rm -rf "$dir"' EXIT
trap 'exit 130' HUP INT TERM

"$binary" -test.list "$run" | grep -E '^(Test|Fuzz|Example)' >"$dir/names" || true
if [ "$shards" -eq 1 ] || [ "$(wc -l <"$dir/names")" -lt 2 ]; then
	"$binary" "$@"
	exit
fi
awk -v n="$shards" -v dir="$dir" '{ f = dir "/" (NR - 1) % n ".names"; printf "%s%s", (seen[f]++ ? "|" : ""), $0 >f }' "$dir/names"

pids=
for names in "$dir"/*.names; do
	shard=$(basename "$names" .names)
	(
		start=$(date +%s)
		status=0
		"$binary" "$@" -test.run "^($(cat "$names"))\$" || status=$?
		echo "$(($(date +%s) - start))" >"$dir/$shard.seconds"
		exit "$status"
	) >"$dir/$shard.log" 2>&1 &
	pids="$pids $!:$shard"
done

failed=
for entry in $pids; do
	shard=${entry#*:}
	if wait "${entry%%:*}"; then
		printf '::group::ok process %s (%s s)\n' "$shard" "$(cat "$dir/$shard.seconds")"
		cat "$dir/$shard.log"
		printf '::endgroup::\n'
	else
		failed="$failed $shard"
	fi
done
for shard in $failed; do
	printf '::group::FAIL process %s (%s s)\n' "$shard" "$(cat "$dir/$shard.seconds")"
	cat "$dir/$shard.log"
	printf '::endgroup::\n'
done

if [ -n "$failed" ]; then
	echo "go-test-shards: failed in process$failed" >&2
	exit 1
fi
