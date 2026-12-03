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
# with fewer than two selected tests runs as go test would run it. On
# SIGHUP, SIGINT or SIGTERM every process is ended and what each had printed
# is shown before the script exits 130.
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
	# As the binary itself, so a signal to this process reaches it.
	rm -rf "$dir"
	exec "$binary" "$@"
fi
awk -v n="$shards" -v dir="$dir" '{ f = dir "/" (NR - 1) % n ".names"; printf "%s%s", (seen[f]++ ? "|" : ""), $0 >f }' "$dir/names"

# A shell that is not interactive starts a background command with SIGINT
# ignored, and a Go binary keeps it ignored, so an interrupt of this script
# would leave the processes running and delete what they had printed. Each
# process therefore runs under a subshell that passes SIGTERM on, and stopped
# sends it to every one the loop below has not waited for yet, waits, and
# prints the output not printed yet: that of those processes under
# "interrupted", whether stopped ended them or they had ended by themselves,
# then that of the ones the loop had found failed.
pids=
failed=
stopped() {
	trap '' HUP INT TERM
	for entry in $pids; do
		[ -e "$dir/${entry#*:}.done" ] || kill -TERM "${entry%%:*}" 2>/dev/null || true
	done
	for entry in $pids; do
		[ ! -e "$dir/${entry#*:}.done" ] || continue
		wait "${entry%%:*}" 2>/dev/null || true
		printf '::group::interrupted process %s\n' "${entry#*:}"
		cat "$dir/${entry#*:}.log"
		printf '::endgroup::\n'
	done
	for shard in $failed; do
		printf '::group::FAIL process %s (%s s)\n' "$shard" "$(cat "$dir/$shard.seconds")"
		cat "$dir/$shard.log"
		printf '::endgroup::\n'
	done
	[ -z "$failed" ] || echo "go-test-shards: failed in process$failed" >&2
	echo "go-test-shards: interrupted" >&2
	exit 130
}
trap stopped HUP INT TERM

for names in "$dir"/*.names; do
	shard=$(basename "$names" .names)
	(
		start=$(date +%s)
		"$binary" "$@" -test.run "^($(cat "$names"))\$" &
		child=$!
		ended=
		trap 'ended=1; kill -TERM "$child" 2>/dev/null' TERM
		status=0
		wait "$child" || status=$?
		# A trapped signal ends the first wait before the process has.
		if [ -n "$ended" ]; then wait "$child" || status=$?; fi
		echo "$(($(date +%s) - start))" >"$dir/$shard.seconds"
		exit "$status"
	) >"$dir/$shard.log" 2>&1 &
	pids="$pids $!:$shard"
done

for entry in $pids; do
	shard=${entry#*:}
	status=0
	wait "${entry%%:*}" || status=$?
	: >"$dir/$shard.done"
	if [ "$status" -eq 0 ]; then
		printf '::group::ok process %s (%s s)\n' "$shard" "$(cat "$dir/$shard.seconds")"
		cat "$dir/$shard.log"
		printf '::endgroup::\n'
	else
		failed="$failed $shard"
	fi
done
trap 'exit 130' HUP INT TERM
for shard in $failed; do
	printf '::group::FAIL process %s (%s s)\n' "$shard" "$(cat "$dir/$shard.seconds")"
	cat "$dir/$shard.log"
	printf '::endgroup::\n'
done

if [ -n "$failed" ]; then
	echo "go-test-shards: failed in process$failed" >&2
	exit 1
fi
