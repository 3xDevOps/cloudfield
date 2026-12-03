#!/bin/sh
# Read-only GitHub calls on a public pull request that conflicts with its base.
r=kubernetes/kubernetes; n=141079
run() { echo "\$ $*"; "$@"; echo; }
run date -u +%Y-%m-%dT%H:%M:%SZ
run gh api repos/$r/pulls/$n --jq '{mergeable,mergeable_state,head:.head.sha}'
sha=$(gh api repos/$r/pulls/$n --jq .head.sha)
run gh api repos/$r/commits/$sha/check-runs --jq .total_count
run gh api repos/$r/commits/$sha/check-suites --jq '{total_count, suites: [.check_suites[] | {app: .app.slug, status, conclusion}]}'
run gh api repos/$r/commits/$sha/status --jq '{state, total_count}'
