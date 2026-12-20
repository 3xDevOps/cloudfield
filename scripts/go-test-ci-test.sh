#!/bin/sh
# go-test-ci.sh: hands gotestsum the packages apart from go test's flags,
# which keep their order and spacing; reruns failed tests only in a merge
# queue run; warns only of tests that passed on their rerun; exits with
# gotestsum's status. Only go is replaced.
set -eu
script_dir=$(CDPATH='' cd -- "$(dirname -- "$0")" && pwd)
tmp=$(mktemp -d)
trap 'rm -rf "$tmp"' EXIT HUP INT TERM
mkdir "$tmp/bin"
export STATE="$tmp" PATH="$tmp/bin:$PATH"

# go records each argument on a line of its own, writes $REPORT to the file
# --rerun-fails-report names and $EVENTS to the --jsonfile, and exits with
# $STATUS.
cat >"$tmp/bin/go" <<'STUB'
#!/bin/sh
set -eu
: >"$STATE/args"
for arg do
	printf '%s\n' "$arg" >>"$STATE/args"
	case $arg in
	--rerun-fails-report=*) printf '%s' "${REPORT:-}" >"${arg#*=}" ;;
	--jsonfile=*) printf '%s' "${EVENTS:-}" >"${arg#*=}" ;;
	esac
done
exit "${STATUS:-0}"
STUB
chmod 0755 "$tmp/bin/go"

fail() {
	echo "go-test-ci-test: $*" >&2
	exit 1
}

run() {
	status=0
	sh "$script_dir/go-test-ci.sh" "$@" >"$tmp/out" 2>&1 || status=$?
}

want_args() {
	printf '%s\n' "$@" >"$tmp/want"
	diff -u "$tmp/want" "$tmp/args" || fail "$label: go got other arguments"
}

label='pull request'
GITHUB_EVENT_NAME=pull_request GOFLAGS='' run -race -run '[a-e]$' ./internal/a \
	-exec "sh '/x/go-test-shards.sh' 4" ./internal/b -timeout 20m
[ "$status" = 0 ] || fail "$label: exit $status"
want_args run gotest.tools/gotestsum@v1.13.0 --format standard-quiet --hide-summary=skipped \
	'--packages=./internal/a ./internal/b' -- -race -run '[a-e]$' -exec "sh '/x/go-test-shards.sh' 4" -timeout 20m

label='pull request failure'
GITHUB_EVENT_NAME=pull_request STATUS=1 run ./internal/a
[ "$status" = 1 ] || fail "$label: exit $status, want 1"

label='verbose'
GITHUB_EVENT_NAME=push GOFLAGS=-v run ./internal/a
grep -qx standard-verbose "$tmp/args" || fail "$label: GOFLAGS=-v did not pick the verbose format"
GITHUB_EVENT_NAME=push GOFLAGS='' run -v ./internal/a
grep -qx standard-verbose "$tmp/args" || fail "$label: -v did not pick the verbose format"

label='merge queue'
GITHUB_EVENT_NAME=merge_group STATUS=1 REPORT='example/a.TestFlaky: 2 runs, 1 failures
example/a.TestBroken/sub_case: 2 runs, 2 failures
example/b.TestAlso: 2 runs, 1 failures
' run -race ./internal/a ./internal/b
[ "$status" = 1 ] || fail "$label: exit $status, want gotestsum's 1"
for flag in --rerun-fails=1 --rerun-fails-max-failures=2 --rerun-fails-abort-on-data-race; do
	grep -qx -- "$flag" "$tmp/args" || fail "$label: no $flag"
done
grep -q '^--rerun-fails-report=' "$tmp/args" || fail "$label: no rerun report"
sed -n '/^--$/,$p' "$tmp/args" | tr '\n' ' ' | grep -qx -- '-- -race ' || fail "$label: go test flags changed"
grep '::warning::' "$tmp/out" >"$tmp/warnings" || true
printf '%s\n' '::warning::passed only on a rerun: example/a.TestFlaky' \
	'::warning::passed only on a rerun: example/b.TestAlso' >"$tmp/want"
diff -u "$tmp/want" "$tmp/warnings" || fail "$label: wrong warnings"

label='merge queue pass'
GITHUB_EVENT_NAME=merge_group run ./internal/a
[ "$status" = 0 ] || fail "$label: exit $status"
! grep -q '::warning::' "$tmp/out" || fail "$label: warned with no rerun"

# A first run whose failed test passed on its rerun, as go test -json and
# gotestsum's rerun write it.
rerun='{"Action":"start","Package":"example/a"}
{"Time":"t","Action":"run","Package":"example/a","Test":"TestOK"}
{"Time":"t","Action":"output","Package":"example/a","Test":"TestOK","Output":"--- PASS: TestOK\n"}
{"Time":"t","Action":"pass","Package":"example/a","Test":"TestOK","Elapsed":0}
{"Time":"t","Action":"run","Package":"example/a","Test":"TestFlaky"}
{"Time":"t","Action":"fail","Package":"example/a","Test":"TestFlaky","Elapsed":0}
{"Time":"t","Action":"fail","Package":"example/a","Elapsed":0.1}
{"Action":"start","Package":"example/a"}
{"Time":"t","Action":"run","Package":"example/a","Test":"TestFlaky"}
{"Time":"t","Action":"pass","Package":"example/a","Test":"TestFlaky","Elapsed":0}
{"Time":"t","Action":"pass","Package":"example/a","Elapsed":0.1}
'

label='merge queue rerun'
GITHUB_EVENT_NAME=merge_group EVENTS=$rerun REPORT='example/a.TestFlaky: 2 runs, 1 failures
' run ./internal/a
[ "$status" = 0 ] || fail "$label: exit $status"
grep -q -- '--jsonfile=' "$tmp/args" || fail "$label: no events file"
grep -qx '::warning::passed only on a rerun: example/a.TestFlaky' "$tmp/out" || fail "$label: no warning"
! grep -q '::error::' "$tmp/out" || fail "$label: refused a complete first run"

label='binary stopped during a test'
GITHUB_EVENT_NAME=merge_group EVENTS='{"Time":"t","Action":"run","Package":"example/a","Test":"TestOK"}
{"Time":"t","Action":"pass","Package":"example/a","Test":"TestOK","Elapsed":0}
{"Time":"t","Action":"run","Package":"example/a","Test":"TestExits"}
{"Time":"t","Action":"run","Package":"example/a","Test":"TestExits/sub"}
{"Time":"t","Action":"fail","Package":"example/a","Elapsed":0.1}
{"Time":"t","Action":"run","Package":"example/a","Test":"TestExits"}
{"Time":"t","Action":"pass","Package":"example/a","Test":"TestExits","Elapsed":0}
{"Time":"t","Action":"pass","Package":"example/a","Elapsed":0.1}
{"Time":"t","Action":"run","Package":"example/b","Test":"TestFine"}
{"Time":"t","Action":"pass","Package":"example/b","Test":"TestFine","Elapsed":0}
{"Time":"t","Action":"pass","Package":"example/b","Elapsed":0.1}
' run ./internal/a ./internal/b
[ "$status" = 1 ] || fail "$label: exit $status, want 1"
grep -qF '::error::example/a stopped during TestExits, so' "$tmp/out" || fail "$label: no error naming the test"
! grep -q 'example/b' "$tmp/out" || fail "$label: blamed a package that passed"
! grep -q 'outside its tests' "$tmp/out" || fail "$label: also blamed the package as a whole"

label='failed outside its tests'
GITHUB_EVENT_NAME=merge_group EVENTS='{"Action":"start","Package":"example/a"}
{"Time":"t","Action":"output","Package":"example/a","Output":"setup failed\n"}
{"Time":"t","Action":"fail","Package":"example/a","Elapsed":0.1}
{"Time":"t","Action":"pass","Package":"example/a","Elapsed":0.1}
' run ./internal/a
[ "$status" = 1 ] || fail "$label: exit $status, want 1"
grep -qx '::error::example/a failed outside its tests; a rerun cannot pass it' "$tmp/out" || fail "$label: no error"

label='outside CI'
GITHUB_EVENT_NAME='' run ./internal/a
grep -q -- --rerun-fails "$tmp/args" && fail "$label: reran outside the merge queue"

label='no packages'
GITHUB_EVENT_NAME=merge_group run -race
[ "$status" = 2 ] || fail "$label: exit $status, want 2"

echo "go-test-ci-test: ok"
