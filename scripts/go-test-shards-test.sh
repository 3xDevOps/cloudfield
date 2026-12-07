#!/bin/sh
# go-test-shards.sh: runs every listed test in exactly one of its processes,
# the processes at the same time and each with go test's flags, prints each
# one's output, fails when one fails, and leaves a binary with fewer than two
# tests to run as it would alone. Interrupted, it ends its processes and
# still prints their output. Only the test binary is replaced.
set -eu
script_dir=$(CDPATH='' cd -- "$(dirname -- "$0")" && pwd)
tmp=$(mktemp -d)
trap 'rm -rf "$tmp"' EXIT HUP INT TERM
export STATE="$tmp" TMPDIR="$tmp"

# The binary lists the names in $TESTS. Run, it records its arguments under
# the first name of its last -test.run, waits until $PROCS processes have
# started (so a serial runner would hang), then reports each name of that
# pattern and fails the names in $FAILING. At a name in $HANGING it records
# its process id and sleeps.
cat >"$tmp/pkg.test" <<'BIN'
#!/bin/sh
set -eu
if [ "$1" = -test.list ]; then
	printf '%s\n' "$2" >"$STATE/list-pattern"
	for name in $TESTS; do echo "$name"; done
	echo "BenchmarkNever"
	echo "ok  	example	0.001s"
	exit 0
fi
args=$*
while [ "$#" -gt 0 ]; do
	case $1 in
	-test.run) pattern=$2 ;;
	-test.run=*) pattern=${1#-test.run=} ;;
	esac
	shift
done
names=${pattern#^(}
names=$(printf '%s' "${names%)\$}" | tr '|' ' ')
first=${names%% *}
printf '%s\n' "$args" >"$STATE/args-$first"
: >"$STATE/started-$first"
tries=0
until [ "$(find "$STATE" -name 'started-*' | wc -l)" -ge "$PROCS" ]; do
	tries=$((tries + 1))
	[ "$tries" -lt 100 ] || { echo "$first: fewer than $PROCS processes ran at once"; exit 92; }
	sleep 0.05
done
status=0
for name in $names; do
	echo "=== RUN   $name"
	case " ${HANGING:-} " in
	*" $name "*) echo "$$" >"$STATE/hanging-pid"; exec sleep 600 ;;
	esac
	case " ${FAILING:-} " in
	*" $name "*) echo "--- FAIL: $name"; status=1 ;;
	*) echo "--- PASS: $name" ;;
	esac
done
exit "$status"
BIN
chmod 0755 "$tmp/pkg.test"

fail() {
	echo "go-test-shards-test: $*" >&2
	exit 1
}

run() {
	rm -f "$tmp"/started-* "$tmp"/args-* "$tmp/list-pattern"
	status=0
	out=$(sh "$script_dir/go-test-shards.sh" "$@" 2>&1) || status=$?
}

export TESTS="TestA TestB TestC TestD FuzzE" FAILING= PROCS=2
run 2 "$tmp/pkg.test" -test.v=true -test.timeout=30m0s
[ "$status" -eq 0 ] || fail "five passing tests exit $status: $out"
[ "$(cat "$tmp/list-pattern")" = . ] || fail "without -test.run the list pattern was: $(cat "$tmp/list-pattern")"
[ "$(cat "$tmp/args-TestA")" = "-test.v=true -test.timeout=30m0s -test.run ^(TestA|TestC|FuzzE)\$" ] || fail "the first process ran with: $(cat "$tmp/args-TestA")"
[ "$(cat "$tmp/args-TestB")" = "-test.v=true -test.timeout=30m0s -test.run ^(TestB|TestD)\$" ] || fail "the second process ran with: $(cat "$tmp/args-TestB")"
for name in $TESTS; do
	[ "$(printf '%s\n' "$out" | grep -c "^--- PASS: $name\$")" -eq 1 ] || fail "$name did not run exactly once: $out"
done
if printf '%s\n' "$out" | grep -q BenchmarkNever; then fail "a benchmark ran: $out"; fi

export FAILING="TestB"
run 2 "$tmp/pkg.test" '-test.run=^(Test|Fuzz)' -test.skip=TestZ
[ "$status" -eq 1 ] || fail "a failing test exits $status: $out"
[ "$(cat "$tmp/list-pattern")" = '^(Test|Fuzz)' ] || fail "the run pattern reached -test.list as: $(cat "$tmp/list-pattern")"
[ "$(cat "$tmp/args-TestA")" = "-test.run=^(Test|Fuzz) -test.skip=TestZ -test.run ^(TestA|TestC|FuzzE)\$" ] || fail "go test's flags did not reach the process: $(cat "$tmp/args-TestA")"
printf '%s\n' "$out" | grep -q '^go-test-shards: failed in process 1$' || fail "the failed process is not named: $out"
printf '%s\n' "$out" | grep -q '^--- FAIL: TestB$' || fail "the failing output is missing: $out"
printf '%s\n' "$out" | grep -q '^--- PASS: TestD$' || fail "a test beside the failure did not report: $out"
printf '%s\n' "$out" | grep -q '^--- PASS: TestA$' || fail "the process beside the failure did not report: $out"
printf '%s\n' "$out" | grep '^::group::' | tail -n 1 | grep -Eq '^::group::FAIL process 1 \([0-9]+ s\)$' || fail "the failure is not printed last: $out"

export TESTS="TestA TestB" FAILING= PROCS=2
run 4 "$tmp/pkg.test"
[ "$status" -eq 0 ] || fail "fewer tests than processes exit $status: $out"
[ "$(printf '%s\n' "$out" | grep -c '^::group::ok')" -eq 2 ] || fail "two tests did not run in two processes: $out"

export TESTS="TestA" PROCS=1
run 4 "$tmp/pkg.test" '-test.run=^(TestA)$'
[ "$status" -eq 0 ] || fail "one test exits $status: $out"
[ "$(cat "$tmp/args-TestA")" = '-test.run=^(TestA)$' ] || fail "one test did not run as go test asked: $(cat "$tmp/args-TestA")"

export TESTS="TestA TestB" FAILING="TestB"
run 1 "$tmp/pkg.test" '-test.run=^(TestA|TestB)$'
[ "$status" -eq 1 ] || fail "a failing test in one process exits $status: $out"
[ "$(cat "$tmp/args-TestA")" = '-test.run=^(TestA|TestB)$' ] || fail "one process did not run as go test asked: $(cat "$tmp/args-TestA")"

# Interrupted while one process hangs: that process is ended, and the output
# of the one that had already failed is still printed.
export TESTS="TestA TestB" FAILING="TestB" HANGING="TestA" PROCS=2
rm -f "$tmp"/started-* "$tmp"/args-* "$tmp/hanging-pid"
sh "$script_dir/go-test-shards.sh" 2 "$tmp/pkg.test" >"$tmp/interrupted.out" 2>&1 &
runner=$!
tries=0
until [ -s "$tmp/hanging-pid" ] && grep -qs -- '--- FAIL: TestB' "$tmp"/go-test-shards.*/1.log; do
	tries=$((tries + 1))
	[ "$tries" -lt 200 ] || fail "the processes did not get as far as a hang and a failure: $(cat "$tmp/interrupted.out")"
	sleep 0.05
done
kill -TERM "$runner"
status=0
wait "$runner" || status=$?
out=$(cat "$tmp/interrupted.out")
[ "$status" -eq 130 ] || fail "an interrupted run exits $status: $out"
[ "$(printf '%s\n' "$out" | grep -c '^--- FAIL: TestB$')" -eq 1 ] || fail "the output of the process that had failed is not printed once: $out"
printf '%s\n' "$out" | grep -q '^=== RUN   TestA$' || fail "the output of the hanging process is lost: $out"
printf '%s\n' "$out" | grep -q '^go-test-shards: interrupted$' || fail "the interrupt is not reported: $out"
if kill -0 "$(cat "$tmp/hanging-pid")" 2>/dev/null; then fail "the hanging process outlived the interrupt"; fi
if ls -d "$tmp"/go-test-shards.* >/dev/null 2>&1; then fail "an interrupted run left its directory"; fi

# Interrupted after the first process had failed and been waited for, while
# the second hangs: the first is reported as failed, once.
export TESTS="TestA TestB" FAILING="TestA" HANGING="TestB"
rm -f "$tmp"/started-* "$tmp"/args-* "$tmp/hanging-pid"
sh "$script_dir/go-test-shards.sh" 2 "$tmp/pkg.test" >"$tmp/interrupted.out" 2>&1 &
runner=$!
tries=0
until [ -s "$tmp/hanging-pid" ] && ls "$tmp"/go-test-shards.*/0.done >/dev/null 2>&1; do
	tries=$((tries + 1))
	[ "$tries" -lt 200 ] || fail "the first process was not waited for: $(cat "$tmp/interrupted.out")"
	sleep 0.05
done
kill -TERM "$runner"
status=0
wait "$runner" || status=$?
out=$(cat "$tmp/interrupted.out")
[ "$status" -eq 130 ] || fail "a run interrupted after a failure exits $status: $out"
[ "$(printf '%s\n' "$out" | grep -c '^--- FAIL: TestA$')" -eq 1 ] || fail "the failed process is not printed once: $out"
printf '%s\n' "$out" | grep -Eq '^::group::FAIL process 0 \([0-9]+ s\)$' || fail "the failed process is not reported as failed: $out"
printf '%s\n' "$out" | grep -q '^::group::interrupted process 1$' || fail "the hanging process is not reported as interrupted: $out"
if printf '%s\n' "$out" | grep -q '^::group::interrupted process 0$'; then fail "a process that had ended is reported as interrupted: $out"; fi
if kill -0 "$(cat "$tmp/hanging-pid")" 2>/dev/null; then fail "the hanging process outlived the second interrupt"; fi

# One selected test runs as the binary itself, so a signal ends it.
export TESTS="TestA" FAILING= HANGING="TestA" PROCS=1
rm -f "$tmp"/started-* "$tmp"/args-* "$tmp/hanging-pid"
sh "$script_dir/go-test-shards.sh" 4 "$tmp/pkg.test" '-test.run=^(TestA)$' >"$tmp/interrupted.out" 2>&1 &
runner=$!
tries=0
until [ -s "$tmp/hanging-pid" ]; do
	tries=$((tries + 1))
	[ "$tries" -lt 200 ] || fail "the single process did not start: $(cat "$tmp/interrupted.out")"
	sleep 0.05
done
[ "$(cat "$tmp/hanging-pid")" = "$runner" ] || fail "one test did not run as the script's own process"
kill -TERM "$runner"
wait "$runner" || true
if kill -0 "$runner" 2>/dev/null; then fail "the single process outlived the signal"; fi
if ls -d "$tmp"/go-test-shards.* >/dev/null 2>&1; then fail "a single process left the script's directory"; fi
unset HANGING

export FAILING="TestB"
run many "$tmp/pkg.test"
[ "$status" -eq 2 ] || fail "a process count that is no number exits $status: $out"

echo "go-test-shards-test: ok"
