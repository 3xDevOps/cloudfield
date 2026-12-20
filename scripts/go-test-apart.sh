#!/bin/sh
# Run each top-level test of one package that matches a pattern in a process
# of its own, several at once, and fail when any of them fails.
#
# usage: go-test-apart.sh <package> <pattern> [go test build flags...]
# `go test` runs a package's tests one after another unless they call
# t.Parallel, and tests that share process state cannot. A suite of tests
# that mostly wait on containers then takes the sum of its tests on a mostly
# idle host. Here the test binary is built once and the binary's own
# -test.list names the tests, so a new test that matches the pattern runs
# without being added anywhere. Every test's output is printed whole after
# all have finished, failures last, and a pattern that matches nothing is an
# error. GO_TEST_APART_JOBS is how many run at once (default: one per CPU,
# at most six). Sixteen at once on four CPUs starved the tests into their
# own timeouts, and on sixteen CPUs eight and twelve at once each lost a
# test that waited too long for its container while six never did.
# GO_TEST_APART_TIMEOUT is each process's -test.timeout (default 30m).
set -eu

[ "$#" -ge 2 ] || { echo "usage: go-test-apart.sh <package> <pattern> [go test build flags...]" >&2; exit 2; }
package=$1
pattern=$2
shift 2
[ -d "$package" ] || { echo "go-test-apart: $package is not a package directory" >&2; exit 2; }

dir=$(mktemp -d "${TMPDIR:-/tmp}/go-test-apart.XXXXXX")
trap 'rm -rf "$dir"' EXIT
trap 'exit 130' HUP INT TERM

go test -c -o "$dir/pkg.test" "$@" "$package"
cd "$package"
"$dir/pkg.test" -test.list "$pattern" | grep '^Test' >"$dir/names" || true
[ -s "$dir/names" ] || { echo "go-test-apart: no test of $package matches $pattern" >&2; exit 1; }

# xargs runs at most $jobs at once. Each process leaves a log, and a marker
# when it fails; a test with no log never ran and counts as failed.
jobs=${GO_TEST_APART_JOBS:-$(getconf _NPROCESSORS_ONLN)}
[ -n "${GO_TEST_APART_JOBS:-}" ] || [ "$jobs" -le 6 ] || jobs=6
GO_TEST_APART_TIMEOUT=${GO_TEST_APART_TIMEOUT:-30m} xargs -P "$jobs" -n 1 sh -c \
	'"$0/pkg.test" -test.run "^$1\$" -test.v -test.timeout "$GO_TEST_APART_TIMEOUT" >"$0/$1.log" 2>&1 || : >"$0/$1.failed"' \
	"$dir" <"$dir/names" || true

failed=
while read -r name; do
	if [ -e "$dir/$name.failed" ] || [ ! -e "$dir/$name.log" ]; then
		failed="$failed $name"
		continue
	fi
	printf '::group::ok %s\n' "$name"
	cat "$dir/$name.log"
	printf '::endgroup::\n'
done <"$dir/names"
for name in $failed; do
	printf '::group::FAIL %s\n' "$name"
	cat "$dir/$name.log" 2>/dev/null || echo "$name did not run"
	printf '::endgroup::\n'
done

count=$(wc -l <"$dir/names" | tr -d ' ')
if [ -n "$failed" ]; then
	echo "go-test-apart: failed:$failed" >&2
	exit 1
fi
echo "go-test-apart: $count tests of $package passed"
