#!/bin/sh
# Cancel the merge queue CI run of a commit at its first failed job, so CI
# gate fails at once instead of after every other job ends.
#
# usage: ci-fail-fast.sh <owner/repository> <full-commit-sha>
# It ends without cancelling once that run has completed, including a run the
# queue reaper cancelled, and gives up when no run appears in 10 minutes. A
# failed lookup or cancel only warns.
set -eu

usage() {
	echo "usage: ci-fail-fast.sh <owner/repository> <full-commit-sha>" >&2
	exit 2
}

[ "$#" -eq 2 ] || usage
repo=$1
sha=$2
printf '%s\n' "$sha" | LC_ALL=C grep -Eq '^[0-9a-f]{40}$' || usage

id=''
tries=0
while [ -z "$id" ]; do
	[ "$tries" -lt 10 ] || { printf '::warning::found no merge queue CI run of %s; cancelling nothing\n' "$sha"; exit 0; }
	tries=$((tries + 1))
	sleep 60
	id=$(gh api "repos/$repo/actions/workflows/ci.yml/runs?event=merge_group&head_sha=$sha&per_page=100" --jq '
		[.workflow_runs[] | select(.path == ".github/workflows/ci.yml" and .event == "merge_group" and .head_sha == "'"$sha"'" and
			(.repository.full_name | ascii_downcase) == ("'"$repo"'" | ascii_downcase) and
			(.head_repository.full_name | ascii_downcase) == ("'"$repo"'" | ascii_downcase))] |
		max_by(.run_number) // empty | .id') || {
		echo "::warning::cannot list the merge queue CI runs of $sha; polling again"
		id=''
	}
done

# Every two minutes: each check makes two calls of the token's 1,000 an hour
# that the repository's workflows share.
while :; do
	sleep 120
	status=$(gh api "repos/$repo/actions/runs/$id" --jq .status) || {
		echo "::warning::cannot read CI run $id; polling again"
		continue
	}
	[ "$status" != completed ] || exit 0
	failed=$(gh api --paginate "repos/$repo/actions/runs/$id/jobs?filter=latest&per_page=100" \
		--jq '.jobs[] | select(.name != "CI gate" and (.conclusion == "failure" or .conclusion == "timed_out")) | .name') || {
		echo "::warning::cannot list the jobs of CI run $id; polling again"
		continue
	}
	[ -n "$failed" ] || continue
	failed=$(printf '%s\n' "$failed" | head -n 1)
	printf '::notice::%s failed; cancelling CI run %s\n' "$failed" "$id"
	[ -z "${GITHUB_STEP_SUMMARY:-}" ] || printf 'Cancelled CI run %s when %s failed.\n' "$id" "$failed" >>"$GITHUB_STEP_SUMMARY"
	gh api -X POST "repos/$repo/actions/runs/$id/cancel" >/dev/null ||
		echo "::warning::could not cancel CI run $id; it may have finished"
	exit 0
done
