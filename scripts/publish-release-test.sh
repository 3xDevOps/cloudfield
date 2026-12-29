#!/bin/sh
set -eu

script_dir=$(CDPATH='' cd -- "$(dirname -- "$0")" && pwd)
tmp=$(mktemp -d)
trap 'rm -rf "$tmp"' EXIT HUP INT TERM

dist="$tmp/dist"
published="$tmp/published"
rebuilt="$tmp/rebuilt"
bin="$tmp/bin"
log="$tmp/gh.log"
built=1111111111111111111111111111111111111111
moved=2222222222222222222222222222222222222222
mkdir -p "$dist" "$published" "$rebuilt" "$bin" "$tmp/state"
printf '%s\n' binary >"$dist/cloudfield-linux-amd64"
(cd "$dist" && sha256sum cloudfield-linux-amd64 >checksums.txt)
sum=$(sha256sum "$dist/cloudfield-linux-amd64" | cut -d ' ' -f 1)
manifest() {
	printf '{"schema":1,"version":"v0.2.0","commit":"%s","published":"%s","assets":{"cloudfield-linux-amd64":{"sha256":"%s","size":7}}}\n' \
		"$1" "$2" "$sum" >"$3/cloudfield-release.json"
}
manifest "$built" now "$dist"
printf '%s\n' signature >"$dist/cloudfield-release.json.sig"
# What an earlier run of the same commit published: the same assets under a
# manifest signed at another time. rebuilt is the same tag from another commit.
cp "$dist"/* "$published"/
cp "$dist"/* "$rebuilt"/
manifest "$built" earlier "$published"
manifest "$moved" earlier "$rebuilt"

# The stub keeps the $GH_TAG release in $GH_STATE_DIR: state is none, draft,
# published, duplicate or error, prerelease its flag, and assets lists its
# assets. GH_PUBLISHED
# names other complete published releases, GH_LEGACY published releases
# without a manifest,
# GH_NOTES the notes GitHub generates and refuses over its length limit,
# GH_DRAFT_BODY a replacement for the draft's binary and GH_RACE a release
# another run publishes just before this run's first Latest change. API answers are JSON
# filtered by the script's own --jq, as gh does.
cat >"$bin/gh" <<'EOF'
#!/bin/sh
set -eu
state_dir=$GH_STATE_DIR
release() {
	jq -n --arg tag "$1" --argjson draft "$2" --argjson prerelease "$3" \
		'{tag_name: $tag, draft: $draft, prerelease: $prerelease, assets: ($ARGS.positional | map({name: .}))}' \
		--args $4
}
complete="cloudfield-linux-amd64 checksums.txt cloudfield-release.json cloudfield-release.json.sig"
if [ "$1" = api ]; then
	shift
	path=
	fields=
	filter=.
	while [ "$#" -gt 0 ]; do
		case $1 in
		--paginate) ;;
		--jq) filter=$2 && shift ;;
		-f) fields="$fields $2" && shift ;;
		*) path=$1 ;;
		esac
		shift
	done
	printf 'api %s%s\n' "$path" "$fields" >>"$GH_LOG"
	state=$(cat "$state_dir/state")
	assets=$(cat "$state_dir/assets")
	prerelease=$(cat "$state_dir/prerelease" 2>/dev/null || echo false)
	case $path in
	*/releases\?per_page=100)
		if [ "$state" = error ] || { [ "$state" = published ] && [ "${GH_RELIST_ERROR:-}" = yes ]; }; then
			echo "HTTP 502: Bad Gateway (https://api.github.com/repos/cloudfield-ai/Cloudfield/releases)" >&2
			exit 1
		fi
		json=$(
			case $state in
			draft) release "$GH_TAG" true "$prerelease" "$assets" ;;
			published)
				if [ "${GH_HIDE_PUBLISHED:-}" != yes ]; then
					release "$GH_TAG" false "$prerelease" "$assets"
				fi
				;;
			duplicate) release "$GH_TAG" true false "" && release "$GH_TAG" true false "" ;;
			esac
			release v9.0.0 false true "$complete"
			for other in ${GH_PUBLISHED:-} $(cat "$state_dir/raced" 2>/dev/null); do
				release "$other" false false "$complete"
			done
			for other in ${GH_LEGACY:-}; do
				release "$other" false false cloudfield-linux-amd64
			done
			for other in ${GH_PRERELEASED:-}; do
				release "$other" false true "$complete"
			done
		)
		printf '%s\n' "$json" | jq -s . | jq -r "$filter"
		;;
	*/releases/generate-notes)
		jq -n --rawfile body "$GH_NOTES" '{name: "notes", body: $body}' | jq -r "$filter"
		;;
	*) exit 2 ;;
	esac
	exit 0
fi
case "$1 $2" in
"release download") printf 'release download %s\n' "$3" >>"$GH_LOG" ;;
"release create")
	for arg in "$@"; do
		case $arg in
		--generate-notes) cp "$GH_NOTES" "$state_dir/notes" ;;
		*/notes) cp "$arg" "$state_dir/notes" ;;
		esac
	done
	printf '%s\n' "$*" | sed 's| [^ ]*/notes$| <notes>|' >>"$GH_LOG"
	if [ "$(jq -Rs length "$state_dir/notes")" -gt 125000 ]; then
		echo "HTTP 422: Validation Failed: body is too long (maximum is 125000 characters)" >&2
		exit 1
	fi
	;;
*) printf '%s\n' "$*" >>"$GH_LOG" ;;
esac
if [ -n "${GH_RACE:-}" ] && [ "$1 $2 ${4:-}" = "release edit --latest=true" ]; then
	echo "$GH_RACE" >"$state_dir/raced"
fi
case "$1 $2 $3" in
"release create $GH_TAG")
	echo draft >"$state_dir/state"
	: >"$state_dir/assets"
	;;
"release upload $GH_TAG")
	shift 4
	for file in "$@"; do
		basename "$file"
	done >>"$state_dir/assets"
	sort -u "$state_dir/assets" -o "$state_dir/assets"
	;;
"release delete-asset $GH_TAG")
	grep -vxF "$4" "$state_dir/assets" >"$state_dir/kept" || true
	mv "$state_dir/kept" "$state_dir/assets"
	;;
"release edit $GH_TAG")
	case $4 in
	--draft=false) echo published >"$state_dir/state" ;;
	--draft=true) echo draft >"$state_dir/state" ;;
	esac
	case ${5:-} in --prerelease=*) echo "${5#--prerelease=}" >"$state_dir/prerelease" ;; esac
	;;
"release download $GH_TAG")
	mkdir -p "$5"
	cp "$DIST"/* "$5"/
	if [ -n "${GH_DRAFT_BODY:-}" ]; then
		printf '%s\n' "$GH_DRAFT_BODY" >"$5/cloudfield-linux-amd64"
	fi
	;;
"release edit "*) ;;
*) exit 2 ;;
esac
EOF
# Serves anonymous downloads of the $GH_TAG release from PUBLIC, except a
# tampered CURL_TAMPER. Another release's cloudfield-release.json comes from
# $OTHERS/<tag>.json, else describes that tag from before channels; none is
# served for CURL_MISSING.
cat >"$bin/curl" <<'EOF'
#!/bin/sh
set -eu
out=
while [ "$#" -gt 1 ]; do
	[ "$1" = --output ] && out="$2"
	shift
done
printf 'curl %s\n' "$1" >>"$GH_LOG"
release=${1%/*}
release=${release##*/}
if [ "$release" != "$GH_TAG" ]; then
	[ "$release" != "${CURL_MISSING:-}" ] || exit 22
	if [ -f "$OTHERS/$release.json" ]; then
		cp "$OTHERS/$release.json" "$out"
	else
		printf '{"schema":1,"version":"%s"}\n' "$release" >"$out"
	fi
elif [ "${1##*/}" = "${CURL_TAMPER:-}" ]; then
	printf '%s\n' tampered >"$out"
else
	cp "$PUBLIC/${1##*/}" "$out"
fi
EOF
# Serves the $GH_TAG tag at GH_TAG_SHA, else at COMMIT.
cat >"$bin/git" <<'EOF'
#!/bin/sh
set -eu
printf 'git %s\n' "$*" >>"$GH_LOG"
printf '%s\trefs/tags/%s\n' "${GH_TAG_SHA:-$COMMIT}" "$GH_TAG"
EOF
chmod 0755 "$bin/gh" "$bin/curl" "$bin/git"
mkdir "$tmp/others"
printf '%s\n%s\n\n%s' "## What's Changed" "* Keep a change by @tester in https://github.com/cloudfield-ai/Cloudfield/pull/1" \
	"**Full Changelog**: https://github.com/cloudfield-ai/Cloudfield/compare/v0.2.0-alpha.3...v0.2.0" >"$tmp/notes.md"
export GH_LOG="$log" GH_STATE_DIR="$tmp/state" DIST="$dist" PUBLIC="$dist" OTHERS="$tmp/others" GH_TAG=v0.2.0 GITHUB_REPOSITORY=cloudfield-ai/Cloudfield COMMIT="$built" GH_NOTES="$tmp/notes.md"
export PATH="$bin:$PATH"

tag="v0.2.0"
url="https://github.com/cloudfield-ai/Cloudfield/releases/download/$tag"
view="api repos/cloudfield-ai/Cloudfield/releases?per_page=100"
resolve="git ls-remote --tags https://github.com/cloudfield-ai/Cloudfield.git refs/tags/$tag refs/tags/$tag^{}"
upload_all="release upload $tag --clobber $dist/checksums.txt $dist/cloudfield-linux-amd64 $dist/cloudfield-release.json $dist/cloudfield-release.json.sig"
complete="cloudfield-linux-amd64 checksums.txt cloudfield-release.json cloudfield-release.json.sig"
expected="$tmp/expected.log"
create="release create $tag --draft --title $tag --notes-file <notes>"
notes_api="api repos/cloudfield-ai/Cloudfield/releases/generate-notes tag_name=$tag"

# GH_STATE and GH_ASSETS set the release each run starts from.
run() {
	: >"$log"
	echo "$GH_STATE" >"$tmp/state/state"
	rm -f "$tmp/state/raced" "$tmp/state/prerelease"
	echo "${GH_PRERELEASE:-false}" >"$tmp/state/prerelease"
	printf '%s\n' "${GH_ASSETS:-}" | tr ' ' '\n' >"$tmp/state/assets"
	sh "$script_dir/publish-release.sh" "$GH_TAG" "$dist" >/dev/null 2>"$tmp/err"
}

# The anonymous manifest downloads that order the releases named.
fetched() {
	for other in "$@"; do
		echo "curl https://github.com/cloudfield-ai/Cloudfield/releases/download/$other/cloudfield-release.json"
	done
}

# Latest settles on $1 after reading the manifests of the releases after it,
# which no earlier listing named.
reconcile_lines() {
	best=$1
	shift
	echo "$view"
	fetched "$@"
	printf '%s\n' "release edit $best --latest=true" "$view"
}

publish_lines() {
	printf '%s\n' \
		"release download $tag" \
		"$resolve" \
		"release edit $tag --draft=false --prerelease=false --latest=false" \
		"curl $url/cloudfield-linux-amd64" \
		"curl $url/checksums.txt" \
		"curl $url/cloudfield-release.json" \
		"curl $url/cloudfield-release.json.sig"
	reconcile_lines "$@"
}

refuses() {
	if "$@"; then
		echo "publish-release succeeded where it must fail: $*" >&2
		exit 1
	fi
}

logged() {
	grep -qxF -- "$1" "$log" || {
		echo "publish-release did not run $1" >&2
		exit 1
	}
}

not_logged() {
	if grep -q -- "$1" "$log"; then
		echo "publish-release ran $1" >&2
		exit 1
	fi
}

# A fresh tag becomes a draft, is verified, published, and takes Latest.
export GH_STATE=none GH_PUBLISHED="v0.1.0 v0.2.0-alpha.3"
run
{
	echo "$view"
	fetched v0.1.0 v0.2.0-alpha.3
	printf '%s\n' "$resolve" \
		"$notes_api previous_tag_name=v0.2.0-alpha.3" "$create" \
		"$upload_all"
	publish_lines "$tag" "$tag"
} >"$expected"
diff -u "$expected" "$log"

# Notes within GitHub's length limit are published as generated, up to the
# limit itself.
cmp "$GH_NOTES" "$tmp/state/notes"
awk 'BEGIN { print "## What'"'"'s Changed"; for (i = 1; i <= 2000; i++)
	printf "* Keep change %d within its limit by @t\303\253ster in https://github.com/cloudfield-ai/Cloudfield/pull/%d\n", i, i }' >"$tmp/long.md"
jq -jRs '.[0:125000]' "$tmp/long.md" >"$tmp/limit.md"
GH_NOTES="$tmp/limit.md" run
cmp "$tmp/limit.md" "$tmp/state/notes"

# The limit counts characters, so multi-byte notes over 125,000 bytes but
# within 125,000 characters are published as generated.
awk 'BEGIN { print "## 変更点"; for (i = 1; i <= 1400; i++)
	printf "* 変更 %d を制限内に保つ by @tester in https://github.com/cloudfield-ai/Cloudfield/pull/%d\n", i, i }' >"$tmp/wide.md"
test "$(wc -c <"$tmp/wide.md")" -gt 125000
test "$(jq -Rs length <"$tmp/wide.md")" -le 125000
GH_NOTES="$tmp/wide.md" run
cmp "$tmp/wide.md" "$tmp/state/notes"

# Longer notes are cut at a line boundary below the limit and end with a
# link to the whole list: the compare view from where the notes start, or
# the tag's commits when nothing comes before it.
cut_to() {
	test "$(jq -Rs length "$tmp/state/notes")" -lt 125000
	test "$(wc -c <"$tmp/state/notes")" -gt 124800
	test "$(tail -n 1 "$tmp/state/notes")" = "Notes cut at GitHub's length limit. Full list: $1"
	sed '$d' "$tmp/state/notes" >"$tmp/kept"
	head -n "$(wc -l <"$tmp/kept")" "$tmp/long.md" | cmp - "$tmp/kept"
}
GH_NOTES="$tmp/long.md" run
logged "$create"
cut_to "https://github.com/cloudfield-ai/Cloudfield/compare/v0.2.0-alpha.3...$tag"
GH_NOTES="$tmp/long.md" GH_PUBLISHED='' run
logged "$notes_api"
cut_to "https://github.com/cloudfield-ai/Cloudfield/commits/$tag"

# A retry finds the draft a partial upload left and completes it.
export GH_STATE=draft GH_ASSETS="cloudfield-linux-amd64"
run
{
	echo "$view"
	fetched v0.1.0 v0.2.0-alpha.3
	echo "$upload_all"
	publish_lines "$tag" "$tag"
} >"$expected"
diff -u "$expected" "$log"

# An asset the draft should not carry is removed before publishing.
export GH_ASSETS="cloudfield-linux-amd64 cloudfield-linux-amd64.old"
run
{
	echo "$view"
	fetched v0.1.0 v0.2.0-alpha.3
	printf '%s\n' "$upload_all" "release delete-asset $tag cloudfield-linux-amd64.old --yes"
	publish_lines "$tag" "$tag"
} >"$expected"
diff -u "$expected" "$log"

# A draft that does not match the manifest stays a draft.
GH_DRAFT_BODY=tampered refuses run
grep -q "draft $tag/cloudfield-linux-amd64 is 9 bytes with sha256 .*; the manifest says 7 bytes with sha256 $sum" "$tmp/err"
not_logged "release edit"

# A tag moved after release-policy is not published: the draft stays a draft
# and no draft is created for a fresh tag.
GH_TAG_SHA=$moved refuses run
grep -q "tag $tag now names $moved; this run built $built, so $tag is not published" "$tmp/err"
not_logged "release edit"
grep -qx draft "$tmp/state/state"
GH_STATE=none GH_TAG_SHA=$moved refuses run
not_logged "release create"

# An older tag that finishes after a newer one leaves Latest on the newer
# one. A published release without a manifest is not complete, so it is not
# Latest even with a higher version, and neither is a prerelease.
export GH_STATE=none GH_PUBLISHED="v0.3.0 v0.1.0 nightly" GH_LEGACY="v0.4.0"
run
{
	echo "$view"
	fetched v0.3.0 v0.1.0
	printf '%s\n' "$resolve" \
		"$notes_api previous_tag_name=v0.1.0" "$create" \
		"$upload_all"
	publish_lines v0.3.0 "$tag"
} >"$expected"
diff -u "$expected" "$log"
export GH_LEGACY=

# A newer release published while this run marks Latest takes it back.
GH_STATE=draft GH_ASSETS="$complete" GH_PUBLISHED="v0.1.0" GH_RACE=v0.3.0 run
{
	echo "$view"
	fetched v0.1.0
	echo "$upload_all"
	publish_lines "$tag" "$tag"
	fetched v0.3.0
	printf '%s\n' "release edit v0.3.0 --latest=true" "$view"
} >"$expected"
diff -u "$expected" "$log"

# A rerun after publication verifies the public assets against the
# published manifest, uploads nothing and settles Latest again.
export GH_STATE=published GH_ASSETS="$complete" GH_PUBLISHED="v0.1.0"
PUBLIC="$published" run
{
	echo "$view"
	fetched "$tag" v0.1.0
	printf '%s\n' \
		"curl $url/cloudfield-release.json" \
		"curl $url/cloudfield-release.json.sig" \
		"curl $url/cloudfield-linux-amd64" \
		"curl $url/checksums.txt"
	reconcile_lines "$tag"
} >"$expected"
diff -u "$expected" "$log"

# A rerun whose tag was published from another commit fails loudly.
PUBLIC="$rebuilt" refuses run
grep -q "tag $tag was published from commit $moved; this run built $built" "$tmp/err"
not_logged "release edit"

# A published asset its manifest does not list fails the rerun.
GH_ASSETS="$complete cloudfield-linux-amd64.old" PUBLIC="$published" refuses run
grep -q "published $tag holds other assets than its cloudfield-release.json lists" "$tmp/err"

# A published release whose assets no longer match its manifest fails.
PUBLIC="$published" CURL_TAMPER=cloudfield-linux-amd64 refuses run
grep -q "$url/cloudfield-linux-amd64 is 9 bytes" "$tmp/err"
not_logged "release upload"

# A release published without a manifest is incomplete: it goes back to a
# draft, then is uploaded, verified and published from there.
export GH_ASSETS="cloudfield-linux-amd64"
run
{
	echo "$view"
	fetched v0.1.0
	printf '%s\n' "release edit $tag --draft=true" "$upload_all"
	publish_lines "$tag" "$tag"
} >"$expected"
diff -u "$expected" "$log"
grep -q "returning it to a draft" "$tmp/err"

# A public download that does not match after publishing fails the job.
export GH_STATE=draft
CURL_TAMPER=cloudfield-linux-amd64 refuses run
grep -q "$url/cloudfield-linux-amd64 is 9 bytes with sha256 .*; the manifest says 7 bytes with sha256 $sum" "$tmp/err"

# A GitHub API failure is reported as GitHub gave it, not as a missing release.
export GH_STATE=error
refuses run
grep -q "HTTP 502: Bad Gateway" "$tmp/err"
printf '%s\n' "$view" >"$expected"
diff -u "$expected" "$log"

# Two releases for one tag are not guessed between.
export GH_STATE=duplicate
refuses run
grep -q "$tag has more than one release" "$tmp/err"

# Writes the cloudfield-release.json another published release $1 serves.
other() {
	printf '%s\n' "$2" >"$OTHERS/$1.json"
}

# Signs $1 into dist's manifest with channel $2, build $3 and hotfix $4.
stamp() {
	jq -n --arg tag "$1" --arg channel "${2:-}" --argjson build "${3:-0}" --argjson hotfix "${4:-0}" \
		--arg commit "$built" --arg sum "$sum" \
		'{schema: 1, version: $tag, commit: $commit, assets: {"cloudfield-linux-amd64": {sha256: $sum, size: 7}}}
		+ (if $channel == "" then {} else {channel: $channel, build: $build} end)
		+ (if $hotfix == 0 then {} else {hotfix: $hotfix} end)' >"$dist/cloudfield-release.json"
}

# Latest is the stable release with the highest (build, hotfix): above a
# stable with a higher version but a lower build, above every release from
# before channels whatever its version, and never a prerelease, a nightly
# or beta published without the prerelease flag, or a release whose
# manifest describes another tag or carries a build without a channel.
other v0.9.0 '{"version":"v0.9.0","channel":"stable","build":3}'
other v0.9.1 '{"version":"v0.9.1","channel":"stable","build":3,"hotfix":1}'
other v0.10.0 '{"version":"v0.10.0","channel":"stable","build":2}'
other v0.11.0-nightly.1 '{"version":"v0.11.0-nightly.1","channel":"nightly","build":9}'
other v0.12.0-beta.1 '{"version":"v0.12.0-beta.1","channel":"beta","build":8}'
other v0.13.0 '{"version":"v0.13.0","build":50}'
other v0.14.0 '{"version":"v0.1.0"}'
other v0.15.0 '{"version":"v0.15.0","channel":"stable","build":"60"}'
others="v0.10.0 v0.9.0 v5.0.0 v0.9.1 v0.12.0-beta.1 v0.13.0 v0.14.0 v0.15.0"
export GH_STATE=published GH_ASSETS="$complete" GH_PUBLISHED="$others" GH_PRERELEASED="v0.11.0-nightly.1"
PUBLIC="$published" run
logged "release edit v0.9.1 --latest=true"
test "$(grep -c -- '--latest=true' "$log")" -eq 1
for bad in v0.13.0 v0.14.0 v0.15.0; do
	grep -q "published release $bad has a cloudfield-release.json for another tag or with invalid channel fields" "$tmp/err"
done
not_logged "download/v0.11.0-nightly.1/"

# Two stable releases of one (build, hotfix) are one commit under two
# labels; the higher version is Latest whichever the listing names first.
other v0.9.2 '{"version":"v0.9.2","channel":"stable","build":3,"hotfix":1}'
for listing in "v0.9.1 v0.9.2" "v0.9.2 v0.9.1"; do
	GH_PUBLISHED="$listing" PUBLIC="$published" run
	logged "release edit v0.9.2 --latest=true"
	not_logged "release edit v0.9.1 --latest=true"
done

# Without a build anywhere, the highest version is Latest, as before.
GH_PUBLISHED="v0.1.0 v5.0.0 v0.3.0-beta.2" PUBLIC="$published" run
logged "release edit v5.0.0 --latest=true"

# A manifest that cannot be read fails the run rather than leaving its
# release out of the order.
CURL_MISSING=v0.9.1 PUBLIC="$published" refuses run
grep -q "cannot read the cloudfield-release.json of published release v0.9.1 to order it" "$tmp/err"
not_logged "--latest=true"

# A nightly or beta is published as a prerelease and never becomes Latest;
# a stable on a channel is published as a release and does.
export GH_STATE=none GH_ASSETS='' GH_PUBLISHED="v0.1.0 v5.0.0" GH_PRERELEASED=''
for c in "v0.3.0-nightly.2 nightly 6 true" "v0.3.0-beta.1 beta 6 true" "v0.3.0 stable 6 false"; do
	# Split on purpose: each case is a few words.
	# shellcheck disable=SC2086
	set -- $c
	stamp "$1" "$2" "$3"
	GH_TAG=$1 run
	logged "api repos/cloudfield-ai/Cloudfield/releases/generate-notes tag_name=$1 previous_tag_name=v5.0.0"
	logged "release create $1 --draft --title $1 --notes-file <notes>"
	logged "release edit $1 --draft=false --prerelease=$4 --latest=false"
	if [ "$4" = true ]; then
		logged "release edit v5.0.0 --latest=true"
		not_logged "release edit $1 --latest=true"
	else
		logged "release edit $1 --latest=true"
	fi
done

# Earlier tags without Cloudfield manifests still bound the release notes.
# Nightly and beta leave Latest alone until the first stable takes it.
export GH_PUBLISHED='' GH_LEGACY="v0.1.0 v0.2.0"
for channel in nightly beta; do
	first="v0.3.0-$channel.1"
	stamp "$first" "$channel" 6
	GH_TAG=$first run
	logged "api repos/cloudfield-ai/Cloudfield/releases/generate-notes tag_name=$first previous_tag_name=v0.2.0"
	logged "release edit $first --draft=false --prerelease=true --latest=false"
	not_logged "--latest=true"
	not_logged "download/v0.2.0/"
	GH_STATE=published GH_PRERELEASE=true GH_ASSETS="$complete" GH_TAG=$first run
	not_logged "release edit"
	not_logged "release upload"
done

# Only a successful listing with the published prerelease and no stable
# manifest permits skipping Latest.
GH_TAG=$first GH_RELIST_ERROR=yes refuses run
grep -q "HTTP 502: Bad Gateway" "$tmp/err"
not_logged "--latest=true"
GH_TAG=$first GH_HIDE_PUBLISHED=yes refuses run
not_logged "--latest=true"
GH_TAG=$first GH_PUBLISHED=v0.13.0 refuses run
grep -q "invalid channel fields" "$tmp/err"
not_logged "--latest=true"

stamp v0.3.0 stable 6
GH_TAG=v0.3.0 GH_PRERELEASED="v0.3.0-nightly.1 v0.3.0-beta.1" run
logged "api repos/cloudfield-ai/Cloudfield/releases/generate-notes tag_name=v0.3.0 previous_tag_name=v0.2.0"
logged "release edit v0.3.0 --latest=true"
GH_TAG=v0.3.0 GH_HIDE_PUBLISHED=yes refuses run
not_logged "--latest=true"

# A nightly tag needs a build, and the manifest's channel must match its tag.
for c in "v0.3.0-nightly.2" "v0.3.0 beta 6" "v0.3.0-beta.1 stable 6" "v0.3.0 stable 6 100"; do
	# Split on purpose: each case is a few words.
	# shellcheck disable=SC2086
	set -- $c
	stamp "$@"
	GH_TAG=$1 refuses run
	grep -q "does not describe $1 with channel fields an updater accepts, or $1 has no versionCode" "$tmp/err"
	not_logged "release create"
done
stamp v0.2.0
export GH_TAG=v0.2.0

# No signature, no release.
rm "$dist/cloudfield-release.json.sig"
refuses run
grep -q "cloudfield-release.json.sig is missing" "$tmp/err"
test ! -s "$log"
