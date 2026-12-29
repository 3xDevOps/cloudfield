#!/bin/sh
# Decides what nightly.yml builds. Run in a full clone of main whose HEAD
# is the main commit the run started from. EVENT is schedule, workflow_run
# (a passed push CI on main) or workflow_dispatch; RUN_ID is this run's id. It reads the tags, the
# releases and the channels release's pointers, has nightly-plan
# ($NIGHTLY_PLAN, built from main) verify them, and walks main back from
# HEAD to the newest commit whose push CI passes release-ci-check.sh. Prints
# key=value lines for GITHUB_OUTPUT: run (true or false), reason, and when
# run is true tag, commit, build and first-pointer.
set -eu

repo="${GITHUB_REPOSITORY:?nightly-plan: GITHUB_REPOSITORY must name the repository}"
tool="${NIGHTLY_PLAN:?nightly-plan: NIGHTLY_PLAN must name the built nightly-plan command}"
event="${EVENT:?nightly-plan: EVENT is empty}"
run_id="${RUN_ID:?nightly-plan: RUN_ID is empty}"
script_dir=$(dirname -- "$0")
# How far back from main's head a green commit is looked for, how long a
# scheduled run waits after the newest nightly was published, and how long
# after the last try it retries a failed one. Runs start every 30 minutes
# and on every passed push CI on main, and a build publishes about 10
# minutes after its run starts, so a 50-minute wait keeps two nightlies at
# least about an hour apart. A failed run's try is counted from that run's
# start, so a 30-minute retry wait would retry at every run; an hour keeps
# retries to about one an hour.
walk="${NIGHTLY_WALK:-30}"
wait_seconds=3000
retry_seconds=3600

fail() {
	echo "nightly-plan: $1" >&2
	exit 1
}

skip() {
	echo "run=false"
	echo "reason=$1"
	exit 0
}

case $event in schedule | workflow_run | workflow_dispatch) ;; *) fail "event $event is not schedule, workflow_run or workflow_dispatch" ;; esac

# A Promote holds the channels group from its start until it publishes,
# through its approvals, and the build below joins that group while this
# run holds the nightly group. Queuing behind a Promote that waits for a
# person would stop every nightly until it is decided, so this run builds
# nothing, before it reads the pointers a Promote may be replacing, and
# later runs plan as usual once the Promote has ended.
promote=$(gh api "repos/$repo/actions/workflows/promote.yml/runs?per_page=100" \
	--jq '[.workflow_runs[] | select(.status != "completed")][0] | .html_url // empty')
[ -z "$promote" ] || skip "a Promote run holds the channels group until it ends: $promote"

tmp=$(mktemp -d)
trap 'rm -rf "$tmp"' EXIT HUP INT TERM
mkdir "$tmp/pointers" "$tmp/manifests"

git for-each-ref --format='%(refname:strip=2) %(objecttype) %(objectname) %(*objectname)%0a%(contents)%00' 'refs/tags/v*' >"$tmp/refs"
gh api --paginate "repos/$repo/releases?per_page=100" \
	--jq '.[] | "\(.tag_name) \(.draft) \(.published_at // "-")"' >"$tmp/releases"

release=$(gh api "repos/$repo/releases/tags/channels") ||
	fail "cannot read the channels release, which holds the pointers"
for name in $(printf '%s' "$release" | jq -r '.assets[].name | select(test("^(nightly|beta|stable)\\.json(\\.sig)?$"))'); do
	gh release download channels --repo "$repo" --pattern "$name" --dir "$tmp/pointers"
done

"$tool" manifests -refs "$tmp/refs" -releases "$tmp/releases" -pointers "$tmp/pointers" >"$tmp/needed"
while read -r tag; do
	gh release download "$tag" --repo "$repo" --pattern cloudfield-release.json --pattern cloudfield-release.json.sig --dir "$tmp/manifests/$tag" </dev/null
done <"$tmp/needed"
"$tool" state -refs "$tmp/refs" -releases "$tmp/releases" -pointers "$tmp/pointers" -manifests "$tmp/manifests" >"$tmp/state"
value() {
	sed -n "s/^$1=//p" "$tmp/state"
}

# A run that build now did not start waits $2 seconds after $1 (a time),
# unless an admin dispatched a run since. GitHub keeps one pending run per
# group and cancels the older one, so a build now waiting behind a running
# build can be replaced by this run.
waited() {
	[ "$event" != workflow_dispatch ] && [ -n "$1" ] || return 0
	since=$(date -u -d "$1" +%Y-%m-%dT%H:%M:%SZ)
	age=$(($(date +%s) - $(date -d "$since" +%s)))
	[ "$age" -lt "$2" ] || return 0
	for actor in $(gh api --paginate "repos/$repo/actions/workflows/nightly.yml/runs?event=workflow_dispatch&created=%3E$since&per_page=100" \
		--jq ".workflow_runs[] | select(.id != $run_id) | .triggering_actor.login" | sort -u); do
		sh "$script_dir/require-admin.sh" "$actor" >/dev/null 2>&1 && return 0
	done
	return 1
}

# A commit main does not hold, or without green push CI, is never built.
green() {
	git merge-base --is-ancestor "$1" HEAD || return 1
	# The first walk after the cutover can reach green commits whose
	# sources cannot produce the binaries the release workflow signs.
	git cat-file -e "$1:cmd/cloudfield-edge/main.go" 2>"$tmp/ci-err" || return 1
	if ! git show "$1:go.mod" 2>"$tmp/ci-err" | grep -Fx 'module github.com/cloudfield-ai/cloudfield' >/dev/null; then
		echo "commit $1 predates the registry move" >"$tmp/ci-err"
		return 1
	fi
	sh "$script_dir/release-ci-check.sh" "$repo" "$1" >/dev/null 2>"$tmp/ci-err"
}

resume=$(value resume-tag)
if [ -n "$resume" ]; then
	commit=$(value resume-commit)
	green "$commit" || fail "$resume was tagged without a published release, but its commit $commit is not a main commit with green push CI: $(cat "$tmp/ci-err" 2>/dev/null)"
	# A failure after tagging that persists is retried by the first run an
	# hour or more after the tag or the newest failed run, whichever is
	# later, usually 60 to 90 minutes; build now retries at once. A re-run
	# keeps its run's created_at, so the latest attempt start counts.
	tried=$(git for-each-ref --format='%(taggerdate:iso-strict)' "refs/tags/$resume")
	failed=$(gh api "repos/$repo/actions/workflows/nightly.yml/runs?status=failure&per_page=100" --jq '[.workflow_runs[] | .run_started_at // .created_at] | max // empty')
	if [ -n "$failed" ] && [ -n "$tried" ] && [ "$(date -d "$failed" +%s)" -gt "$(date -d "$tried" +%s)" ]; then tried=$failed; fi
	waited "$tried" "$retry_seconds" || skip "$resume was last tried at $tried by a run that failed; a scheduled run retries it an hour after that"
	echo "run=true"
	echo "reason=resuming $resume, which a failed run tagged without publishing"
	echo "tag=$resume"
	echo "commit=$commit"
	echo "build=$(value resume-build)"
	echo "first-pointer=$(value first-pointer)"
	exit 0
fi

newest=$(value newest-commit)
commit=
for candidate in $(git rev-list --first-parent --max-count="$walk" HEAD); do
	[ "$candidate" != "$newest" ] || skip "$candidate, the newest green main commit, is already $(value newest-tag)"
	if green "$candidate"; then
		commit=$candidate
		break
	fi
done
[ -n "$commit" ] || skip "none of main's last $walk commits has green push CI"

published=$(value newest-published-at)
waited "$published" "$wait_seconds" || skip "$(value newest-tag) was published at $published; a scheduled nightly waits 50 minutes after the last was published"

echo "run=true"
echo "reason=building $commit"
echo "tag=$(value next-tag)"
echo "commit=$commit"
echo "build=$(value next-build)"
echo "first-pointer=$(value first-pointer)"
