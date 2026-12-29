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
printf 'Existing' >"$file"
git add "$file"
git commit -qm seed
git clone -q --depth=1 "file://$tmp/upstream" "$tmp/runner"
cd "$tmp/runner"
git sparse-checkout set --no-cone "/$file"

pr() {
	: >calls
	jq -n --arg login "$1" --arg repo "${2:-example/fork}" '{pull_request: {number: 7, user: {login: $login}, head: {repo: {full_name: $repo}, ref: "bot/agent-pins"}}}' >"$GITHUB_EVENT_PATH"
	GITHUB_EVENT_NAME=pull_request_target sh "$here/contributor-gate.sh"
}
approve() {
	: >calls
	jq -n --arg login "$1" --arg author "$2" '{issue: {number: 5, user: {login: $author}}, comment: {user: {login: $login}, body: "ok, preLGTMpost!"}}' >"$GITHUB_EVENT_PATH"
	GITHUB_EVENT_NAME=issue_comment sh "$here/contributor-gate.sh"
}
closed() {
	grep -q 'PATCH repos/example/project/pulls/7 -f state=closed' calls
	grep -q 'issues/7/comments .*Thanks for your interest' calls
	grep -q 'Wait for a maintainer to approve this first issue' calls
}

for author in existing writer admin 'dependabot[bot]' 'github-actions[bot]'; do
	pr "$author"
	test ! -s calls
done
pr 'pins[bot]' example/project
test ! -s calls
pr 'pins[bot]' example/fork
closed
pr Exist
closed
approve stranger Newcomer
test ! -s calls
if approve unavailable Newcomer; then exit 1; fi
pr Newcomer
closed
approve writer Newcomer
grep -q 'issues/5/comments .*@Newcomer.*verified contributor' calls
approve admin newcomer
test ! -s calls
approve admin Another
for author in Existing Newcomer Another; do
	pr "$author"
	test ! -s calls
done

git -C "$tmp/upstream" switch -q contributor-approvals
grep -v Newcomer "$tmp/upstream/$file" >revoked
mv revoked "$tmp/upstream/$file"
git -C "$tmp/upstream" commit -qam revoke
pr Newcomer
closed
pr Another
test ! -s calls
echo 'contributor gate tests passed'
