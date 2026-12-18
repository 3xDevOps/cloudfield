#!/bin/sh
# release-proof.sh: judges made-up logs. A release on time and one after a
# logged hold pass; a late one, an early one, a due time nothing answered,
# an unreadable line and an empty log each fail and are named.
set -eu
script_dir=$(CDPATH='' cd -- "$(dirname -- "$0")" && pwd)

fail() {
	echo "release-proof-test: $*" >&2
	exit 1
}

# line prints one line of the record as the server writes it.
line() {
	what=$1 run=$2 rule=$3 due=$4 at=$5
	shift 5
	printf '2026/01/01 00:00:00 INFO scheduler: timed release %s run=%s rule=%s due=2026-01-01T00:00:00.000Z due_unix=%s at_unix=%s%s\n' "$what" "$run" "$rule" "$due" "$at" "${1:+ reason=\"$1\"}"
}

run() {
	status=0
	out=$(sh "$script_dir/release-proof.sh" "$@" 2>&1) || status=$?
}

log=$(
	echo '2026/01/01 00:00:00 INFO scheduler: launch steps run=run-a total_ms=10'
	line due run-a finished 3600 10
	line done run-a finished 3600 3610
	line due run-b helper 900 20
	line done run-b helper 900 1200
)
run <<EOF
$log
EOF
[ "$status" -eq 0 ] || fail "two releases inside the grace exit $status: $out"
printf '%s\n' "$out" | grep -q '^release-proof: 2 on time, 0 after a hold, 0 late, 0 early, 0 missing, 0 held now, 0 not yet due, 0 holds logged, 0 lines unreadable$' || fail "summary: $out"

run <<EOF
$(line due run-a finished 3600 10)
$(line done run-a finished 3600 3901)
EOF
[ "$status" -eq 1 ] || fail "a release 301 s late exits $status: $out"
printf '%s\n' "$out" | grep -q '^late: run-a (finished) was released 301 s after its time 3600$' || fail "the late release is not named: $out"

run --grace 600 <<EOF
$(line due run-a finished 3600 10)
$(line done run-a finished 3600 3901)
EOF
[ "$status" -eq 0 ] || fail "the same release with a 600 s grace exits $status: $out"

run <<EOF
$(line due run-a finished 3600 10)
$(line done run-a finished 3600 3599)
EOF
[ "$status" -eq 1 ] || fail "a release before its time exits $status: $out"
printf '%s\n' "$out" | grep -q '^early: run-a (finished) was released 1 s before its time 3600$' || fail "the early release is not named: $out"

# A hold with its reason answers a due time, and so does a release after it.
run --now 90000 <<EOF
$(line due run-a finished 3600 10)
$(line held run-a finished 3600 3600 'F3: the sandbox is awake')
$(line done run-a finished 3600 7200)
$(line due run-b finished 3600 10)
$(line held run-b finished 3600 3601 'F5: this server cannot prove that the work is saved')
EOF
[ "$status" -eq 0 ] || fail "a release after a hold and a standing hold exit $status: $out"
printf '%s\n' "$out" | grep -q '^held: run-b (finished) due at 3600: F5: this server cannot prove that the work is saved$' || fail "the hold lost its reason: $out"
printf '%s\n' "$out" | grep -q ' 1 after a hold, .* 1 held now, .* 2 holds logged' || fail "summary: $out"

# Due and never answered: by the end of the log, by a later time, and by
# the line that dropped it.
run <<EOF
$(line due run-a finished 3600 10)
2026/01/01 01:20:00 INFO scheduler: launch steps run=run-b total_ms=10
EOF
[ "$status" -eq 1 ] || fail "a quiet log hid a missing release: $out"
printf '%s\n' "$out" | grep -q '^missing: run-a ' || fail "missing release at end of log: $out"

run --now 4000 <<EOF
$(line due run-a finished 3600 10)
EOF
[ "$status" -eq 1 ] || fail "a due time nothing answered exits $status: $out"
printf '%s\n' "$out" | grep -q '^missing: run-a (finished) was due at 3600 and nothing released or held it by 4000$' || fail "the missing release is not named: $out"

run <<EOF
$(line due run-a finished 3600 10)
$(line due run-a finished 9000 5400)
$(line done run-a finished 9000 9001)
EOF
[ "$status" -eq 1 ] || fail "a time that moved long after it had come exits $status: $out"
printf '%s\n' "$out" | grep -q '^missing: run-a (finished) was due at 3600 and nothing released or held it by 5400$' || fail "the moved time is not named: $out"

run <<EOF
$(line due run-a finished 3600 10)
$(line off run-a finished 3600 5000)
EOF
[ "$status" -eq 1 ] || fail "a time dropped long after it had come exits $status: $out"

# A time that moves or stops applying before it comes is no miss, and one
# still ahead is not judged.
run --now 3700 <<EOF
$(line due run-a finished 3600 10)
$(line due run-a finished 5000 1400)
$(line off run-a finished 5000 2000)
$(line due run-b helper 3600 10)
EOF
[ "$status" -eq 0 ] || fail "times that moved, stopped or are not yet past the grace exit $status: $out"
printf '%s\n' "$out" | grep -q ' 0 missing, 0 held now, 1 not yet due' || fail "summary: $out"

# A release whose due line is older than the log is still judged.
run <<EOF
$(line done run-a finished 3600 9000)
EOF
[ "$status" -eq 1 ] || fail "a late release with no due line exits $status: $out"

run <<EOF
2026/01/01 00:00:00 INFO scheduler: timed release done run=run-a rule=finished due=x
EOF
[ "$status" -eq 1 ] || fail "a line with no times exits $status: $out"
printf '%s\n' "$out" | grep -q '^unreadable: ' || fail "the unreadable line is not shown: $out"

run <<EOF
2026/01/01 00:00:00 INFO scheduler: launch steps run=run-a total_ms=10
EOF
[ "$status" -eq 1 ] || fail "a log with no record exits $status: $out"
printf '%s\n' "$out" | grep -q 'holds no record of a timed release' || fail "an empty record is not explained: $out"

run --grace soon </dev/null
[ "$status" -eq 2 ] || fail "a grace that is no number exits $status: $out"

echo "release-proof-test: ok"
