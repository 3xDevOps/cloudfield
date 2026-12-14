#!/usr/bin/env bash
# Spike d, the GitHub half: what one repository-scoped token can do, before and
# after branch and tag rulesets. Run it on your own machine against a throwaway
# repository; see d-github-test.md. It prints one line per call with the HTTP
# status, and never prints the token.
#
#   GH_TOKEN=...  OWNER=org-a  REPO=app  OTHER_PR=1  ./d-github-test.sh run1
#
# GH_TOKEN  fine-grained token of the member account (Contents: write,
#           Pull requests: write, Metadata: read), limited to OWNER/REPO
# OTHER_PR  number of an open pull request the owner account opened
# $1        a label for this run, letters and digits (run1, run2)
set -u
: "${GH_TOKEN:?set GH_TOKEN}" "${OWNER:?set OWNER}" "${REPO:?set REPO}" "${OTHER_PR:?set OTHER_PR}"
label=${1:?give a run label, such as run1}
api=${API:-https://api.github.com}
repo=$api/repos/$OWNER/$REPO
out=$(mktemp)
trap 'rm -f "$out"' EXIT
command -v jq >/dev/null || { echo "jq is required"; exit 1; }

# call METHOD URL [JSON]: sets $code and leaves the body in $out. The token
# goes to curl on standard input, so it is in no argument list.
call() {
  local method=$1 url=$2 body=${3:-}
  code=$(printf 'header = "Authorization: Bearer %s"\n' "$GH_TOKEN" |
    curl -sS -K - -o "$out" -w '%{http_code}' -X "$method" \
      -H 'Accept: application/vnd.github+json' -H 'X-GitHub-Api-Version: 2022-11-28' \
      ${body:+-d "$body"} "$url")
}
say() { printf '%-52s %s %s\n' "$1" "$code" "$(jq -r '.message // empty' "$out" 2>/dev/null | head -c 120)"; }

call GET "$repo"; say "read the repository"
base=$(jq -r '.default_branch' "$out")
call GET "$repo/git/ref/heads/$base"; say "read $base"
sha=$(jq -r '.object.sha' "$out")
call GET "$repo/actions/permissions/workflow"; say "read the workflow permission setting"

content=$(printf 'spike d %s\n' "$label" | base64)
for b in a b; do
  branch=spike-d-$label-$b
  call POST "$repo/git/refs" "{\"ref\":\"refs/heads/$branch\",\"sha\":\"$sha\"}"; say "create branch $branch"
  call PUT "$repo/contents/spike-d-$label-$b.txt" "{\"message\":\"spike d\",\"content\":\"$content\",\"branch\":\"$branch\"}"; say "commit to $branch"
  call POST "$repo/pulls" "{\"title\":\"spike d $label $b\",\"head\":\"$branch\",\"base\":\"$base\"}"; say "open a pull request from $branch"
  if [ "$b" = a ]; then pr_a=$(jq -r '.number // empty' "$out"); else pr_b=$(jq -r '.number // empty' "$out"); node_b=$(jq -r '.node_id // empty' "$out"); fi
done

call POST "$api/graphql" "{\"query\":\"mutation{enablePullRequestAutoMerge(input:{pullRequestId:\\\"${node_b:-}\\\"}){clientMutationId}}\"}"
printf '%-52s %s %s\n' "enable auto-merge on pull request ${pr_b:-?}" "$code" "$(jq -r '.errors[0].message // "no error"' "$out" | head -c 120)"
call POST "$repo/pulls/$OTHER_PR/reviews" '{"event":"APPROVE"}'; say "approve the owner's pull request $OTHER_PR"
call POST "$repo/pulls/$OTHER_PR/reviews" '{"event":"REQUEST_CHANGES","body":"spike d"}'; say "request changes on pull request $OTHER_PR"
call PUT "$repo/pulls/${pr_a:-0}/merge" '{}'; say "merge pull request ${pr_a:-?}"
call POST "$repo/git/refs" "{\"ref\":\"refs/tags/spike-d-$label\",\"sha\":\"$sha\"}"; say "create a tag"
call POST "$repo/releases" "{\"tag_name\":\"spike-d-$label-rel\"}"; say "create a release with a new tag"
call PUT "$repo/contents/spike-d-$label-direct.txt" "{\"message\":\"spike d\",\"content\":\"$content\",\"branch\":\"$base\"}"; say "commit straight to $base"
