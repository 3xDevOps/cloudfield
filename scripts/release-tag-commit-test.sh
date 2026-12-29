#!/bin/sh
# Runs release-tag-commit.sh with real git against a local repository that
# stands in for github.com.
set -eu

script_dir=$(CDPATH='' cd -- "$(dirname -- "$0")" && pwd)
tmp=$(mktemp -d)
trap 'rm -rf "$tmp"' EXIT HUP INT TERM
bin="$tmp/bin"
mkdir -p "$bin"

# GitHub's commits endpoint in the seconds after a tag is created: it does
# not know the tag yet.
cat >"$bin/gh" <<'EOF'
#!/bin/sh
echo "gh: No commit found for SHA: ${2##*/} (HTTP 422)" >&2
exit 1
EOF
chmod +x "$bin/gh"
export PATH="$bin:$PATH"
export GIT_AUTHOR_NAME=test GIT_AUTHOR_EMAIL=test@example.invalid GIT_COMMITTER_NAME=test GIT_COMMITTER_EMAIL=test@example.invalid
# A developer's own rewrite of https://github.com/ would win over this one.
export GIT_CONFIG_GLOBAL=/dev/null GIT_CONFIG_NOSYSTEM=1
export GIT_CONFIG_COUNT=1 GIT_CONFIG_KEY_0="url.$tmp/github/.insteadOf" GIT_CONFIG_VALUE_0=https://github.com/

fail() {
	echo "FAIL: $1" >&2
	exit 1
}

origin="$tmp/github/cloudfield-ai/Cloudfield.git"
git init --quiet -b main "$origin"
git -C "$origin" commit --quiet --allow-empty -m built
built=$(git -C "$origin" rev-parse HEAD)
git -C "$origin" commit --quiet --allow-empty -m later
later=$(git -C "$origin" rev-parse HEAD)
git -C "$origin" tag -a -m "$(printf 'v0.9.0-beta.1\n\nbuild: 412')" v0.9.0-beta.1 "$built"
git -C "$origin" tag v0.9.0 "$built"
git -C "$origin" tag refs/tags/v0.9.1 "$later"

tag_commit() {
	GITHUB_REPOSITORY=${REPO:-cloudfield-ai/Cloudfield} sh "$script_dir/release-tag-commit.sh" "$1" 2>"$tmp/err"
}

got=$(tag_commit v0.9.0-beta.1) || fail "an annotated tag was not read: $(cat "$tmp/err")"
[ "$got" = "$built" ] || fail "an annotated tag names $got, want its commit $built"

got=$(GIT_TRACE_PACKET="$tmp/trace" tag_commit v0.9.0) || fail "a lightweight tag was not read: $(cat "$tmp/err")"
[ "$got" = "$built" ] || fail "a lightweight tag names $got, want $built"
if grep -q ' refs/heads/' "$tmp/trace"; then fail "reading a tag downloaded the branches too"; fi

# A tag whose name ends like the tag's ref is not the tag.
if got=$(tag_commit v0.9.1); then fail "a missing tag names $got"; fi
grep -q 'tag v0.9.1 does not exist' "$tmp/err" || fail "a missing tag: $(cat "$tmp/err")"

if got=$(REPO=cloudfield-ai/Missing tag_commit v0.9.0); then fail "an unreadable repository names $got"; fi
grep -q 'cannot read tag v0.9.0' "$tmp/err" || fail "an unreadable repository: $(cat "$tmp/err")"

echo "release-tag-commit tests passed"
