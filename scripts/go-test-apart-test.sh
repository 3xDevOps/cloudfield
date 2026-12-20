#!/bin/sh
# go-test-apart.sh: runs every listed test in its own process at the same
# time up to a limit, prints each one's output, fails when one fails or none matches, and
# passes the build flags to go. Only go and the test binary are replaced.
set -eu
script_dir=$(CDPATH='' cd -- "$(dirname -- "$0")" && pwd)
tmp=$(mktemp -d)
trap 'rm -rf "$tmp"' EXIT HUP INT TERM
mkdir -p "$tmp/bin" "$tmp/pkg"
export PATH="$tmp/bin:$PATH" STATE="$tmp" TMPDIR="$tmp"

# `go test -c -o <binary> [flags] <package>` writes a binary that lists the
# names in $TESTS and, for -test.run, waits until every listed test has
# started (so a serial runner would hang), then fails the names in $FAILING.
cat >"$tmp/bin/go" <<'STUB'
#!/bin/sh
set -eu
[ "$1" = test ] && [ "$2" = -c ] && [ "$3" = -o ] || exit 90
out=$4
shift 4
printf '%s\n' "$*" >"$STATE/go-args"
cat >"$out" <<'BIN'
#!/bin/sh
set -eu
if [ "$1" = -test.list ]; then
	printf '%s\n' "$2" >"$STATE/list-pattern"
	for name in $TESTS; do echo "$name"; done
	echo "ok  	example	0.001s"
	exit 0
fi
[ "$1" = -test.run ] || exit 91
name=${2#^}
name=${name%\$}
printf '%s\n' "$*" >"$STATE/args-$name"
: >"$STATE/started-$name"
tries=0
for other in $TESTS; do
	until [ -e "$STATE/started-$other" ]; do
		tries=$((tries + 1))
		[ "$tries" -lt 100 ] || { echo "$name: $other never started beside it"; exit 92; }
		sleep 0.05
	done
done
echo "=== RUN   $name"
case " ${FAILING:-} " in *" $name "*) echo "--- FAIL: $name"; exit 1 ;; esac
echo "--- PASS: $name"
BIN
chmod 0755 "$out"
STUB
chmod 0755 "$tmp/bin/go"

fail() {
	echo "go-test-apart-test: $*" >&2
	exit 1
}

run() {
	rm -f "$tmp"/started-* "$tmp"/args-*
	status=0
	out=$(cd "$tmp" && sh "$script_dir/go-test-apart.sh" "$@" 2>&1) || status=$?
}

export TESTS="TestA TestB TestC" FAILING= GO_TEST_APART_JOBS=3
run ./pkg '^Test(A|B|C)' -race -tags integration
[ "$status" -eq 0 ] || fail "three passing tests exit $status: $out"
[ "$(cat "$tmp/go-args")" = "-race -tags integration ./pkg" ] || fail "build flags reached go as: $(cat "$tmp/go-args")"
[ "$(cat "$tmp/list-pattern")" = '^Test(A|B|C)' ] || fail "the pattern reached -test.list as: $(cat "$tmp/list-pattern")"
for name in TestA TestB TestC; do
	[ "$(cat "$tmp/args-$name")" = "-test.run ^$name\$ -test.v -test.timeout 30m" ] || fail "$name ran with: $(cat "$tmp/args-$name")"
	printf '%s\n' "$out" | grep -q "^--- PASS: $name\$" || fail "the output of $name is missing: $out"
done
printf '%s\n' "$out" | grep -q '^go-test-apart: 3 tests of ./pkg passed$' || fail "no summary: $out"

export FAILING="TestB"
run ./pkg '^Test'
[ "$status" -eq 1 ] || fail "a failing test exits $status: $out"
printf '%s\n' "$out" | grep -q '^go-test-apart: failed: TestB$' || fail "the failed test is not named: $out"
printf '%s\n' "$out" | grep -q '^--- FAIL: TestB$' || fail "the failing output is missing: $out"
printf '%s\n' "$out" | grep -q '^--- PASS: TestC$' || fail "a test beside the failure did not report: $out"
[ "$(printf '%s\n' "$out" | grep '^::group::' | tail -n 1)" = "::group::FAIL TestB" ] || fail "the failure is not printed last: $out"

export TESTS="" FAILING=
run ./pkg '^TestNothing'
[ "$status" -eq 1 ] || fail "a pattern that matches nothing exits $status: $out"
printf '%s\n' "$out" | grep -q 'no test of ./pkg matches' || fail "an empty match is not explained: $out"

export TESTS="TestA" GO_TEST_APART_TIMEOUT=5m
run ./pkg '^TestA'
[ "$status" -eq 0 ] || fail "one test exits $status: $out"
[ "$(cat "$tmp/args-TestA")" = "-test.run ^TestA\$ -test.v -test.timeout 5m" ] || fail "the timeout was not passed: $(cat "$tmp/args-TestA")"
unset GO_TEST_APART_TIMEOUT

# One at a time: the first test never sees the second start beside it.
export TESTS="TestA TestB" GO_TEST_APART_JOBS=1
run ./pkg '^Test'
[ "$status" -eq 1 ] || fail "two tests with one job exit $status: $out"
printf '%s\n' "$out" | grep -q '^TestA: TestB never started beside it$' || fail "one job still ran two tests at once: $out"
printf '%s\n' "$out" | grep -q '^--- PASS: TestB$' || fail "the second test did not run after the first: $out"
export GO_TEST_APART_JOBS=3

run ./missing '^Test'
[ "$status" -eq 2 ] || fail "a missing package exits $status: $out"

echo "go-test-apart-test: ok"
