#!/bin/sh
# Prints the commit tag $1 names, peeling an annotated tag, and fails when
# the tag does not exist. It reads the ref from git, as a fetch does: the
# API's commits endpoint answered 422 for a tag created a second earlier.
set -eu

if [ "$#" -ne 1 ]; then
	echo "usage: release-tag-commit.sh <tag>" >&2
	exit 2
fi
tag="$1"
repo="${GITHUB_REPOSITORY:?release-tag-commit: GITHUB_REPOSITORY must name the repository}"

fail() {
	echo "release-tag-commit: $1" >&2
	exit 1
}

# The second pattern asks for the peeled line. ls-remote matches a pattern
# against the end of a ref name, so only the exact names count.
refs=$(git ls-remote --tags "https://github.com/$repo.git" "refs/tags/$tag" "refs/tags/$tag^{}") ||
	fail "cannot read tag $tag from $repo"
commit=$(printf '%s\n' "$refs" | awk -v ref="refs/tags/$tag" '
	$2 == ref "^{}" { peeled = $1 }
	$2 == ref { plain = $1 }
	END { print (peeled == "" ? plain : peeled) }')
[ -n "$commit" ] || fail "tag $tag does not exist in $repo"
echo "$commit"
