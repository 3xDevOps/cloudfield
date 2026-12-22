#!/bin/sh
# ci-fail-fast.sh: finds the newest merge queue CI run of the commit, cancels
# it once at the first failed or timed out job other than CI gate, ends
# without cancelling once that run completed or none appeared, and keeps
# polling past a failed lookup. Only gh and sleep are replaced.
set -eu
script_dir=$(CDPATH='' cd -- "$(dirname -- "$0")" && pwd)
tmp=$(mktemp -d)
trap 'rm -rf "$tmp"' EXIT HUP INT TERM
mkdir -p "$tmp/bin"
sha=0123456789abcdef0123456789abcdef01234567
export FIXTURES="$tmp/f" PATH="$tmp/bin:$PATH" SHA="$sha"

# Each lookup reads its next fixture, find.1, find.2 and so on, and applies
# --jq with the real jq, as gh does. A fixture FAIL fails the lookup.
cat >"$tmp/bin/gh" <<'STUB'
#!/bin/sh
set -eu
[ "$1" = api ] || exit 90
shift
if [ "$1" = -X ]; then
	[ "$*" = "-X POST repos/o/r/actions/runs/7/cancel" ] || { echo "$*" >>"$FIXTURES/unexpected"; exit 91; }
	echo 7 >>"$FIXTURES/cancelled"
	[ "${FAIL:-}" != cancel ] || exit 1
	exit 0
fi
[ "$1" != --paginate ] || shift
case $1 in
"repos/o/r/actions/workflows/ci.yml/runs?event=merge_group&head_sha=$SHA&per_page=100") name=find ;;
repos/o/r/actions/runs/7) name=status ;;
"repos/o/r/actions/runs/7/jobs?filter=latest&per_page=100") name=jobs ;;
*) echo "$1" >>"$FIXTURES/unexpected"; exit 91 ;;
esac
[ "$2" = --jq ] || exit 92
n=$(($(cat "$FIXTURES/$name.calls" 2>/dev/null || echo 0) + 1))
echo "$n" >"$FIXTURES/$name.calls"
[ -e "$FIXTURES/$name.$n" ] || { echo "$name lookup $n" >>"$FIXTURES/unexpected"; exit 93; }
[ "$(cat "$FIXTURES/$name.$n")" != FAIL ] || exit 1
jq -r "$3" "$FIXTURES/$name.$n"
STUB
# A script that never ends is stopped instead of hanging the test.
cat >"$tmp/bin/sleep" <<'STUB'
#!/bin/sh
echo "$1" >>"$FIXTURES/sleeps"
[ "$(wc -l <"$FIXTURES/sleeps")" -lt 20 ] || kill "$PPID"
STUB
chmod 0755 "$tmp/bin/gh" "$tmp/bin/sleep"

fail() {
	echo "ci-fail-fast-test: $*" >&2
	exit 1
}

fresh() {
	rm -rf "$FIXTURES"
	mkdir "$FIXTURES"
	: >"$FIXTURES/cancelled"
	: >"$FIXTURES/sleeps"
}

put() {
	printf '%s\n' "$2" >"$FIXTURES/$1"
}

run() {
	what=$1
	GITHUB_STEP_SUMMARY="$FIXTURES/summary" sh "$script_dir/ci-fail-fast.sh" o/r "$sha" >"$FIXTURES/out" || fail "$what: exit $?"
	[ ! -e "$FIXTURES/unexpected" ] || fail "$what: unexpected requests: $(tr '\n' ' ' <"$FIXTURES/unexpected")"
	cancelled=$(tr '\n' ' ' <"$FIXTURES/cancelled")
	sleeps=$(tr '\n' ' ' <"$FIXTURES/sleeps")
}

ci_run() {
	jq -nc --arg sha "$sha" --argjson id "$1" --argjson number "$2" --arg path "${3:-.github/workflows/ci.yml}" --arg repo "${4:-o/r}" '{
		id: $id, run_number: $number, path: $path, event: "merge_group", head_sha: $sha,
		repository: {full_name: $repo}, head_repository: {full_name: $repo}
	}'
}

status() {
	printf '{"status":"%s"}\n' "$1"
}

# jobs '<conclusion> <name>'...
jobs() {
	printf '%s\n' "$@" | jq -Rnc '{jobs: [inputs | capture("^(?<conclusion>[^ ]+) (?<name>.+)$") |
		.conclusion |= (if . == "null" then null else . end)]}'
}

found=$({ ci_run 6 11; ci_run 7 12; ci_run 8 20 .github/workflows/ci-ready.yml; ci_run 9 30 .github/workflows/ci.yml x/r; } |
	jq -sc '{workflow_runs: .}')
none='{"workflow_runs":[]}'

fresh
put find.1 FAIL
put find.2 "$none"
put find.3 "$found"
put status.1 "$(status in_progress)"
put jobs.1 "$(jobs 'success changes' 'null lint')"
put status.2 "$(status in_progress)"
put jobs.2 "$(jobs 'failure CI gate' 'failure unit-tests (cli 1/2) / run' 'failure lint')"
run failure
[ "$cancelled" = "7 " ] || fail "failure: cancelled [$cancelled], want [7 ]"
[ "$sleeps" = "60 60 60 120 120 " ] || fail "failure: slept [$sleeps]"
grep -q '::warning::cannot list the merge queue CI runs' "$FIXTURES/out" || fail "a failed run lookup gave no warning"
grep -qF '::notice::unit-tests (cli 1/2) / run failed; cancelling CI run 7' "$FIXTURES/out" || fail "no notice naming the first failed job"
grep -qF 'unit-tests (cli 1/2) / run' "$FIXTURES/summary" || fail "no summary line naming the first failed job"

fresh
put find.1 "$found"
put status.1 "$(status in_progress)"
put jobs.1 "$(jobs 'timed_out lint')"
run timed_out
[ "$cancelled" = "7 " ] || fail "timed_out: cancelled [$cancelled], want [7 ]"

fresh
put find.1 "$found"
put status.1 "$(status in_progress)"
put jobs.1 "$(jobs 'failure CI gate' 'cancelled lint' 'skipped suite / arm64' 'success changes')"
put status.2 "$(status completed)"
run 'ignored conclusions'
[ -z "$cancelled" ] || fail "CI gate, cancelled or skipped cancelled [$cancelled]"
[ "$sleeps" = "60 120 120 " ] || fail "ignored conclusions: slept [$sleeps]"

fresh
put find.1 "$found"
put status.1 FAIL
put status.2 "$(status in_progress)"
put jobs.1 FAIL
put status.3 "$(status in_progress)"
put jobs.2 "$(jobs 'failure lint')"
run 'failed lookups'
[ "$cancelled" = "7 " ] || fail "failed lookups: cancelled [$cancelled], want [7 ]"
[ "$(grep -c '::warning::cannot' "$FIXTURES/out")" -eq 2 ] || fail "failed lookups: want two warnings, got: $(cat "$FIXTURES/out")"

fresh
put find.1 "$found"
put status.1 "$(status in_progress)"
put jobs.1 "$(jobs 'failure lint')"
export FAIL=cancel
run 'failed cancel'
unset FAIL
grep -q '::warning::could not cancel CI run 7' "$FIXTURES/out" || fail "a failed cancel gave no warning"

fresh
for n in 1 2 3 4 5 6 7 8 9 10; do put "find.$n" "$none"; done
run 'no run'
[ "$sleeps" = "60 60 60 60 60 60 60 60 60 60 " ] || fail "no run: slept [$sleeps]"
grep -q '::warning::found no merge queue CI run' "$FIXTURES/out" || fail "no run: gave no warning"

for args in o/r "o/r 0123abc" "o/r $sha extra"; do
	# shellcheck disable=SC2086 # split on purpose
	sh "$script_dir/ci-fail-fast.sh" $args 2>/dev/null && fail "arguments [$args] exited 0"
	[ "$?" -eq 2 ] || fail "arguments [$args] did not exit 2"
done
