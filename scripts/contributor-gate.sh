#!/bin/sh
set -eu

repo="repos/$GITHUB_REPOSITORY"
event=$GITHUB_EVENT_PATH
file=.github/APPROVED_CONTRIBUTORS
ref=refs/heads/contributor-approvals

maintainer() {
	permission=$(gh api "$repo/collaborators/$1/permission" --jq .permission) || exit 1
	case $permission in
	admin|maintain|write) return 0 ;;
	*) return 1 ;;
	esac
}

# Seed from the default branch until the first approval. Never check out
# the approvals branch or run anything from a contributor's branch.
load_list() {
	head=$(git ls-remote --refs origin "$ref")
	base=HEAD
	if [ -n "$head" ]; then
		git fetch -q --no-tags --depth=1 origin "$ref"
		base=FETCH_HEAD
	fi
	list=$(git show "$base:$file")
}

approved() {
	printf '%s\n' "$list" | grep -Fxiq -- "$author"
}

case $GITHUB_EVENT_NAME in
issue_comment)
	maintainer "$(jq -r .comment.user.login "$event")" || exit 0
	author=$(jq -r .issue.user.login "$event")
	number=$(jq -r .issue.number "$event")
	git config user.name 'github-actions[bot]'
	git config user.email '41898282+github-actions[bot]@users.noreply.github.com'
	while :; do
		load_list
		if approved; then exit 0; fi
		printf '%s\n' "$list" "$author" >"$file"
		git read-tree "$base"
		git add -- "$file"
		commit=$(git commit-tree "$(git write-tree)" -p "$base" -m "chore: verify $author from issue #$number")
		if git push origin "$commit:$ref"; then break; fi
		# Reapply only if another approval advanced the branch under us.
		current=$(git ls-remote --refs origin "$ref")
		[ "$current" != "$head" ] || exit 1
	done
	gh api "$repo/issues/$number/comments" -f body="@$author, you're now a verified contributor. You can open or reopen your PR." --silent
	;;
pull_request_target)
	author=$(jq -r .pull_request.user.login "$event")
	number=$(jq -r .pull_request.number "$event")
	case $author in
	'dependabot[bot]'|'github-actions[bot]') exit 0 ;;
	Copilot|*'[bot]')
		if jq -e '.pull_request | .head.repo.full_name == env.GITHUB_REPOSITORY and
			(.head.ref == "bot/agent-pins" or .user.login == "Copilot")' "$event" >/dev/null; then exit 0; fi
		;;
	*) if maintainer "$author"; then exit 0; fi ;;
	esac
	load_list
	if approved; then exit 0; fi
	gh api -X PATCH "$repo/pulls/$number" -f state=closed --silent
	gh api "$repo/issues/$number/comments" -f body="Thanks for your interest in contributing to Cloudfield!

Before submitting your first PR, please:

1. Open an issue explaining what you want to change and why.
2. Wait for a maintainer to approve this first issue. The approval will also make you a verified contributor.

Once approved, you can submit this and future PRs without repeating this process.

This PR has been automatically closed." --silent
	;;
esac
