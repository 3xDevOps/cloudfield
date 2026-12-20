#!/bin/sh
# go test as CI runs it, through gotestsum. In a merge queue run
# (GITHUB_EVENT_NAME merge_group) a test that failed runs once more, and its
# package passes when the rerun does, unless the run had a data race or more
# than two failed tests. Each test that passed only on its rerun is printed
# as a ::warning:: annotation. Every other run fails on the first failure, as
# go test does. Every CI run goes through gotestsum, not only the merge
# queue's: go test caches the results of `go test -json` apart from plain
# go test's, and pull requests, the merge queue and main share one cache.
#
# usage: go-test-ci.sh <go test flags and packages>
# An argument that starts with ./ is a package; gotestsum takes the packages
# apart from the flags, which it passes to go test unchanged.
set -u

count=$#
packages=''
i=0
while [ "$i" -lt "$count" ]; do
	arg=$1
	shift
	i=$((i + 1))
	case $arg in
	./*) packages="${packages:+$packages }$arg" ;;
	*) set -- "$@" "$arg" ;;
	esac
done
[ -n "$packages" ] || { echo "usage: go-test-ci.sh <go test flags and packages>" >&2; exit 2; }

format=standard-quiet
for arg in ${GOFLAGS:-} "$@"; do
	[ "$arg" != -v ] || format=standard-verbose
done

if [ "${GITHUB_EVENT_NAME:-}" != merge_group ]; then
	exec go run gotest.tools/gotestsum@v1.13.0 --format "$format" --hide-summary=skipped \
		--packages="$packages" -- "$@"
fi

report=$(mktemp)
events=$(mktemp)
trap 'rm -f "$report" "$events"' EXIT
status=0
go run gotest.tools/gotestsum@v1.13.0 --format "$format" --hide-summary=skipped \
	--rerun-fails=1 --rerun-fails-max-failures=2 --rerun-fails-abort-on-data-race \
	--rerun-fails-report="$report" --jsonfile="$events" --packages="$packages" -- "$@" || status=$?
# gotestsum writes "<package>.<test>: <runs> runs, <failures> failures" for
# each test it ran again.
sed -n 's/^\(.*\): \([0-9]*\) runs, \([0-9]*\) failures$/\1 \2 \3/p' "$report" |
	while read -r test runs failures; do
		[ "$failures" -ge "$runs" ] || echo "::warning::passed only on a rerun: $test"
	done
[ "$status" = 0 ] || exit "$status"

# gotestsum reruns only the tests that failed. A package whose first run
# failed outside its tests, or whose test binary stopped during a test (an
# os.Exit, a kill), never ran some of its tests, so no rerun can pass it.
# The events file holds every run; a package's first run ends at its first
# package-level event.
awk '
function field(name) {
	if (!match($0, "\"" name "\":\"[^\"]*\"")) return ""
	return substr($0, RSTART + length(name) + 4, RLENGTH - length(name) - 5)
}
/"Action":"(output|start|pause|cont|bench)"/ { next }
{
	action = field("Action"); pkg = field("Package"); test = field("Test")
	if (pkg in done) next
	if (test == "") { done[pkg] = action; next }
	if (action == "run") started[pkg, test] = 1
	else { ended[pkg, test] = 1; if (action == "fail") failed[pkg] = 1 }
}
END {
	for (key in started) {
		split(key, part, SUBSEP)
		if (key in ended) continue
		cut[part[1]] = 1
		print "::error::" part[1] " stopped during " part[2] ", so its later tests never ran; a rerun cannot pass it"
	}
	for (pkg in done) if (done[pkg] == "fail" && !(pkg in failed) && !(pkg in cut)) print "::error::" pkg " failed outside its tests; a rerun cannot pass it"
}' "$events" >"$report"
[ ! -s "$report" ] || { cat "$report"; exit 1; }
