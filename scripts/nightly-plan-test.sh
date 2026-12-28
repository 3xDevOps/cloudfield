#!/bin/sh
set -eu

script_dir=$(CDPATH='' cd -- "$(dirname -- "$0")" && pwd)
tmp=$(mktemp -d)
trap 'rm -rf "$tmp"' EXIT HUP INT TERM
bin="$tmp/bin"
scripts="$tmp/scripts"
mkdir -p "$bin" "$scripts"
cp "$script_dir/nightly-plan.sh" "$script_dir/require-admin.sh" "$scripts/"

# release-ci-check.sh passes for the commits listed in $STATE/green.
cat >"$scripts/release-ci-check.sh" <<'EOF'
#!/bin/sh
grep -qx "$2" "$STATE/green" || { echo "release-ci-check: not green" >&2; exit 1; }
echo "https://github.com/cloudfield-ai/Cloudfield/actions/runs/1"
EOF

# gh: $STATE/dispatchers are the triggering actors of workflow_dispatch
# runs after the newest nightly, $STATE/admins the admins.
cat >"$bin/gh" <<'EOF'
#!/bin/sh
set -eu
echo "gh $*" >>"$STATE/log"
case "$*" in
"api --paginate repos/cloudfield-ai/Cloudfield/releases?per_page=100 "*) echo "v0.8.7 false 2026-11-01T00:00:00Z" ;;
"api repos/cloudfield-ai/Cloudfield/releases/tags/channels") echo '{"assets":[{"name":"stable.json"},{"name":"stable.json.sig"},{"name":"other.txt"}]}' ;;
"release download "*)
	while [ "$#" -gt 1 ]; do
		[ "$1" = --dir ] && { mkdir -p "$2"; : >"$2/downloaded"; }
		shift
	done
	;;
"api --paginate repos/cloudfield-ai/Cloudfield/actions/workflows/nightly.yml/runs?"*)
	for actor in $(cat "$STATE/dispatchers"); do echo "$actor"; done
	;;
"api repos/cloudfield-ai/Cloudfield/actions/workflows/nightly.yml/runs?status=failure&per_page=100 "*)
	# $STATE/failed.json is the API's answer; the script's --jq runs on it.
	[ -f "$STATE/failed.json" ] || exit 0
	while [ "$1" != --jq ]; do shift; done
	jq -r "$2" "$STATE/failed.json"
	;;
"api repos/cloudfield-ai/Cloudfield/actions/workflows/promote.yml/runs?per_page=100 "*)
	# $STATE/promote.json is the API's answer; the script's --jq runs on it.
	[ -f "$STATE/promote.json" ] || exit 0
	while [ "$1" != --jq ]; do shift; done
	jq -r "$2" "$STATE/promote.json"
	;;
"api repos/cloudfield-ai/Cloudfield/collaborators/"*)
	user=${2#repos/cloudfield-ai/Cloudfield/collaborators/}
	user=${user%/permission}
	if grep -qx "$user" "$STATE/admins"; then echo admin; else echo write; fi
	;;
*) echo "gh stub: unexpected $*" >&2; exit 2 ;;
esac
EOF

# The tool prints $STATE/state for state and nothing for manifests.
cat >"$bin/nightly-plan" <<'EOF'
#!/bin/sh
echo "nightly-plan $1" >>"$STATE/log"
[ "$1" = state ] && cat "$STATE/state"
exit 0
EOF
chmod +x "$bin/gh" "$bin/nightly-plan" "$scripts/release-ci-check.sh"

fail() {
	echo "FAIL: $1" >&2
	exit 1
}

# main: c1 (the newest nightly) <- c2 <- c3 <- c4 (head).
repo="$tmp/repo"
git init -q "$repo"
for i in 1 2 3 4; do
	if [ "$i" = 2 ]; then
		mkdir -p "$repo/cmd/cloudfield-edge"
		: >"$repo/cmd/cloudfield-edge/main.go"
		git -C "$repo" add cmd/cloudfield-edge/main.go
		echo 'module github.com/previous/cloudfield' >"$repo/go.mod"
		git -C "$repo" add go.mod
	elif [ "$i" = 3 ]; then
		echo 'module github.com/cloudfield-ai/cloudfield' >"$repo/go.mod"
		git -C "$repo" add go.mod
	fi
	git -C "$repo" -c user.name=t -c user.email=t@example.com commit -q --allow-empty -m "c$i"
done
c() { git -C "$repo" rev-parse "HEAD~$((4 - $1))"; }
git -C "$repo" -c user.name=t -c user.email=t@example.com tag -a v0.9.0-nightly.1 -m "$(printf 'v0.9.0-nightly.1\n\nbuild: 2')" "$(c 1)"
side=$(git -C "$repo" -c user.name=t -c user.email=t@example.com commit-tree -m side "$(git -C "$repo" rev-parse 'HEAD^{tree}')")

# A nightly published 49 minutes ago holds a scheduled run back, one
# published 51 minutes ago does not; a try 40 minutes ago holds a retry back,
# one 70 minutes ago does not.
recent=$(date -u -d '-49 minutes' +%Y-%m-%dT%H:%M:%SZ)
old=$(date -u -d '-51 minutes' +%Y-%m-%dT%H:%M:%SZ)
tried=$(date -u -d '-40 minutes' +%Y-%m-%dT%H:%M:%SZ)
retry=$(date -u -d '-70 minutes' +%Y-%m-%dT%H:%M:%SZ)
older=$(date -u -d '-90 minutes' +%Y-%m-%dT%H:%M:%SZ)

reset() {
	export STATE="$tmp/state"
	rm -rf "$STATE"
	mkdir -p "$STATE"
	: >"$STATE/log"
	: >"$STATE/dispatchers"
	echo alice >"$STATE/admins"
	printf '%s\n' "$(c 1)" >"$STATE/green"
	cat >"$STATE/state" <<EOF
newest-tag=v0.9.0-nightly.1
newest-commit=$(c 1)
newest-published-at=$old
resume-tag=
resume-commit=
resume-build=
next-tag=v0.9.0-nightly.2
next-build=3
first-pointer=false
EOF
}

set_state() {
	sed -i "s|^$1=.*|$1=$2|" "$STATE/state"
}

plan() {
	(cd "$repo" && PATH="$bin:$PATH" GITHUB_REPOSITORY=cloudfield-ai/Cloudfield NIGHTLY_PLAN=nightly-plan \
		EVENT="$1" RUN_ID=99 sh "$scripts/nightly-plan.sh") >"$tmp/out" 2>"$tmp/err"
}

want() {
	grep -qxF "$1" "$tmp/out" || fail "$2: want $1 in: $(cat "$tmp/out") $(cat "$tmp/err")"
}

# The head is not green; the walk takes the newest green commit below it.
reset
printf '%s\n' "$(c 1)" "$(c 2)" "$(c 3)" >"$STATE/green"
plan schedule || fail "walk: $(cat "$tmp/err")"
want run=true walk
want "commit=$(c 3)" walk
want tag=v0.9.0-nightly.2 walk
want build=3 walk
want first-pointer=false walk
grep -q '^nightly-plan manifests' "$STATE/log" || fail "the manifests the state needs were not asked for"
grep -q 'release download channels .*--pattern stable.json ' "$STATE/log" || fail "stable.json was not downloaded"
if grep -q 'other.txt' "$STATE/log"; then fail "a non-pointer asset was downloaded"; fi

# Before the first green push after the cutover, only c1 has green CI.
reset
set_state newest-commit ""
plan schedule || fail "cutover: $(cat "$tmp/err")"
want run=false "do not build pre-cutover sources"
set_state resume-tag v0.9.0-nightly.2
set_state resume-commit "$(c 1)"
if plan schedule; then fail "resumed a pre-cutover tag"; fi
grep -q 'cmd/cloudfield-edge/main.go' "$tmp/err" || fail "pre-cutover refusal: $(cat "$tmp/err")"

echo "$(c 2)" >>"$STATE/green"
set_state resume-commit "$(c 2)"
if plan schedule; then fail "resumed a tag from the previous registry"; fi
grep -q 'predates the registry move' "$tmp/err" || fail "registry refusal: $(cat "$tmp/err")"

# Nothing above the newest nightly is green: stop at it, never below it.
reset
plan schedule || fail "no new green: $(cat "$tmp/err")"
want run=false "no new green"
grep -q 'is already v0.9.0-nightly.1' "$tmp/out" || fail "reason: $(cat "$tmp/out")"

# A scheduled run waits 50 minutes after the newest nightly was published.
reset
printf '%s\n' "$(c 4)" >"$STATE/green"
set_state newest-published-at "$recent"
plan schedule || fail "wait: $(cat "$tmp/err")"
want run=false wait
grep -q 'a scheduled nightly waits 50 minutes after the last was published' "$tmp/out" || fail "wait reason: $(cat "$tmp/out")"

# A non-admin's dispatch does not skip the wait; an admin's does.
echo mallory >"$STATE/dispatchers"
plan schedule || fail "non-admin dispatch: $(cat "$tmp/err")"
want run=false "non-admin dispatch"
printf 'mallory\nalice\n' >"$STATE/dispatchers"
plan schedule || fail "admin dispatch: $(cat "$tmp/err")"
want run=true "admin dispatch"
want "commit=$(c 4)" "admin dispatch"

# Build now skips the wait without asking.
: >"$STATE/dispatchers"
: >"$STATE/log"
plan workflow_dispatch || fail "build now: $(cat "$tmp/err")"
want run=true "build now"
if grep -q 'nightly.yml/runs?event=workflow_dispatch' "$STATE/log"; then fail "build now looked up dispatches"; fi

# A start on a passed push CI waits like a scheduled run.
reset
printf '%s\n' "$(c 4)" >"$STATE/green"
set_state newest-published-at "$recent"
plan workflow_run || fail "workflow_run wait: $(cat "$tmp/err")"
want run=false "workflow_run wait"
set_state newest-published-at "$old"
plan workflow_run || fail "workflow_run: $(cat "$tmp/err")"
want run=true workflow_run
want "commit=$(c 4)" workflow_run

# A Promote that has not ended holds the channels group: no run builds,
# build now included, until it ends.
reset
printf '%s\n' "$(c 4)" >"$STATE/green"
cat >"$STATE/promote.json" <<'EOF2'
{"workflow_runs":[
{"status":"waiting","html_url":"https://github.com/cloudfield-ai/Cloudfield/actions/runs/7"},
{"status":"completed","html_url":"https://github.com/cloudfield-ai/Cloudfield/actions/runs/6"}]}
EOF2
for event in schedule workflow_run workflow_dispatch; do
	plan "$event" || fail "promote $event: $(cat "$tmp/err")"
	want run=false "promote $event"
	want "reason=a Promote run holds the channels group until it ends: https://github.com/cloudfield-ai/Cloudfield/actions/runs/7" "promote $event"
done
echo '{"workflow_runs":[{"status":"completed","html_url":"https://github.com/cloudfield-ai/Cloudfield/actions/runs/6"}]}' >"$STATE/promote.json"
plan schedule || fail "promote ended: $(cat "$tmp/err")"
want run=true "promote ended"

# The first nightly: no newest, first-pointer passed on.
reset
printf '%s\n' "$(c 4)" >"$STATE/green"
set_state newest-tag ''
set_state newest-commit ''
set_state newest-published-at ''
set_state first-pointer true
plan schedule || fail "first: $(cat "$tmp/err")"
want first-pointer=true first
want "commit=$(c 4)" first

# A tag a failed run left is resumed, with its numbers, once its commit is
# a green main commit; another commit is refused.
reset
printf '%s\n' "$(c 3)" >"$STATE/green"
set_state resume-tag v0.9.0-nightly.2
set_state resume-commit "$(c 3)"
set_state resume-build 3
plan schedule || fail "resume: $(cat "$tmp/err")"
want tag=v0.9.0-nightly.2 resume
want "commit=$(c 3)" resume
want build=3 resume
set_state resume-commit "$(c 4)"
if plan schedule; then fail "a resume of a commit without green CI was accepted"; fi
grep -q 'not a main commit with green push CI' "$tmp/err" || fail "resume refusal: $(cat "$tmp/err")"
echo "$side" >>"$STATE/green"
set_state resume-commit "$side"
if plan schedule; then fail "a resume of a commit off main was accepted"; fi

# A resumed tag whose run failed recently waits an hour on a schedule, by
# its tagger date; build now resumes it at once.
reset
printf '%s\n' "$(c 3)" >"$STATE/green"
set_state resume-tag v0.9.0-nightly.2
set_state resume-commit "$(c 3)"
set_state resume-build 3
GIT_COMMITTER_DATE=$tried git -C "$repo" -c user.name=t -c user.email=t@example.com tag -a v0.9.0-nightly.2 -m "$(printf 'v0.9.0-nightly.2\n\nbuild: 3')" "$(c 3)"
plan schedule || fail "recent resume: $(cat "$tmp/err")"
want run=false "recent resume"
grep -q 'retries it an hour after that' "$tmp/out" || fail "recent resume reason: $(cat "$tmp/out")"
grep -q "created=%3E$(date -u -d "$tried" +%Y-%m-%dT%H:%M:%SZ)&" "$STATE/log" || fail "dispatches since the tag were not looked up: $(cat "$STATE/log")"
plan workflow_dispatch || fail "build now resume: $(cat "$tmp/err")"
want tag=v0.9.0-nightly.2 "build now resume"
git -C "$repo" tag -d v0.9.0-nightly.2 >/dev/null
GIT_COMMITTER_DATE=$retry git -C "$repo" -c user.name=t -c user.email=t@example.com tag -a v0.9.0-nightly.2 -m "$(printf 'v0.9.0-nightly.2\n\nbuild: 3')" "$(c 3)"
plan schedule || fail "old resume: $(cat "$tmp/err")"
want tag=v0.9.0-nightly.2 "old resume"
# An old tag whose last run failed recently still waits an hour from that run.
# A re-run of an older run counts by its latest attempt, not its creation.
cat >"$STATE/failed.json" <<EOF
{"workflow_runs":[
{"created_at":"$retry","run_started_at":"$retry"},
{"created_at":"$older","run_started_at":"$tried"}]}
EOF
plan schedule || fail "recently failed resume: $(cat "$tmp/err")"
want run=false "recently failed resume"
grep -q 'was last tried at' "$tmp/out" || fail "recently failed reason: $(cat "$tmp/out")"
echo '{"workflow_runs":[]}' >"$STATE/failed.json"
plan schedule || fail "no failed run: $(cat "$tmp/err")"
want tag=v0.9.0-nightly.2 "no failed run"
rm "$STATE/failed.json"
git -C "$repo" tag -d v0.9.0-nightly.2 >/dev/null

# No green commit in the walk.
reset
: >"$STATE/green"
set_state newest-commit ''
plan schedule || fail "none green: $(cat "$tmp/err")"
want run=false "none green"

if (cd "$repo" && PATH="$bin:$PATH" GITHUB_REPOSITORY=cloudfield-ai/Cloudfield NIGHTLY_PLAN=nightly-plan EVENT=push RUN_ID=1 sh "$scripts/nightly-plan.sh") >/dev/null 2>&1; then
	fail "a push event was accepted"
fi

echo "nightly-plan tests passed"
