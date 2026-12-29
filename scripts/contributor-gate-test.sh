#!/bin/sh
set -eu

here=$(CDPATH='' cd -- "$(dirname -- "$0")" && pwd)
tmp=$(mktemp -d)
trap 'rm -rf "$tmp"' EXIT HUP INT TERM
export GITHUB_REPOSITORY=example/project GITHUB_EVENT_PATH="$tmp/event" PATH="$tmp:$PATH"
export GIT_CONFIG_GLOBAL=/dev/null GIT_CONFIG_NOSYSTEM=1
cat >"$tmp/gh" <<'SH'
#!/bin/sh
case "$*" in
*/collaborators/writer/permission*) echo write ;;
*/collaborators/admin/permission*) echo admin ;;
*/collaborators/unavailable/permission*) exit 1 ;;
*/collaborators/*/permission*) echo read ;;
*--paginate*issues/*/comments*) jq -r "$5" comments ;;
*--paginate*pulls*) jq -c "$5" pulls ;;
*issues/5/comments*)
	if [ -f fail-comment ]; then exit 1; fi
	jq -n --arg text "$4" '[{id: 12, user: {login: "github-actions[bot]"}, body: $text}]' >comments
	echo "$*" >>calls ;;
*) echo "$*" >>calls ;;
esac
SH
chmod +x "$tmp/gh"

file=.github/APPROVED_CONTRIBUTORS
git init -q -b main "$tmp/upstream"
cd "$tmp/upstream"
git config user.name Test
git config user.email test@example.org
mkdir .github
printf '101 Existing' >"$file"
git add "$file"
git commit -qm seed
git clone -q --depth=1 "file://$tmp/upstream" "$tmp/runner"
cd "$tmp/runner"
git sparse-checkout set --no-cone "/$file"
echo '[]' >comments

pr() {
	: >calls
	jq -n --arg login "$1" --argjson id "$2" --arg repo "${3:-example/fork}" '{pull_request: {number: 7, user: {login: $login, id: $id}, head: {repo: {full_name: $repo}, ref: "bot/agent-pins"}}}' >"$GITHUB_EVENT_PATH"
	GITHUB_EVENT_NAME=pull_request_target sh "$here/contributor-gate.sh"
}
approve() {
	: >calls
	jq -n --arg login "$1" --arg author "$2" --argjson id "${3:-102}" --argjson issue "${4:-5}" '{issue: {number: $issue, user: {login: $author, id: $id}}, comment: {user: {login: $login, id: 40}, body: "ok, preLGTMpost!"}}' >"$GITHUB_EVENT_PATH"
	GITHUB_EVENT_NAME=issue_comment sh "$here/contributor-gate.sh"
}
closed() {
	grep -q 'PATCH repos/example/project/pulls/7 -f state=closed' calls
	grep -q 'issues/7/comments .*Thanks for your interest' calls
	grep -q 'Wait for a maintainer to approve this first issue' calls
}

for author in writer admin 'dependabot[bot]' 'github-actions[bot]'; do
	pr "$author" 40
	test ! -s calls
done
pr 'pins[bot]' 41 example/project
test ! -s calls
pr 'pins[bot]' 41 example/fork
closed
pr Renamed 101
test ! -s calls
pr Existing 1010
closed
approve stranger Newcomer
test ! -s calls
if approve unavailable Newcomer; then exit 1; fi
pr Newcomer 102
closed
touch fail-comment
if approve writer Newcomer; then exit 1; fi
rm fail-comment
approve writer Newcomer
grep -q 'issues/5/comments .*@Newcomer.*verified contributor.*ask a maintainer to reopen' calls
approve admin newcomer
test ! -s calls
approve admin Another 103
approve writer Newcomer 102 6
test ! -s calls
pr Renamed 101
test ! -s calls
pr Newcomer 102
test ! -s calls

# A missed event must not keep an unverified PR open.
echo '[{"number":7,"user":{"login":"New","id":77}},{"number":8,"user":{"login":"Another","id":103}}]' >pulls
GITHUB_EVENT_NAME=schedule sh "$here/contributor-gate.sh"
closed
if grep -q 'pulls/8' calls; then exit 1; fi
: >calls
echo '[{"number":6,"user":{"login":"unavailable","id":66}},{"number":7,"user":{"login":"New","id":77}}]' >pulls
if GITHUB_EVENT_NAME=schedule sh "$here/contributor-gate.sh"; then exit 1; fi
closed
if grep -q 'pulls/6' calls; then exit 1; fi

git -C "$tmp/upstream" switch -q contributor-approvals
grep -v Newcomer "$tmp/upstream/$file" >revoked
mv revoked "$tmp/upstream/$file"
git -C "$tmp/upstream" commit -qam revoke
pr Newcomer 102
closed
pr Another 103
test ! -s calls
echo 'contributor gate tests passed'
