#!/bin/bash
# Streams each dashboard-e2e job log (4 at a time) and keeps only lines that matter.
set -u
cd /tmp/lead/scratch/1456
mkdir -p hits
one() {
  id=$1
  f="hits/$id.txt"
  [ -e "$f" ] && return 0
  gh api --allow-escape-sequences "repos/3xDevOps/cloudfield/actions/jobs/$id/logs" 2>/dev/null \
    | grep -aE 'ERR_NETWORK_CHANGED|watches-durability|flaky|[0-9]+ passed|[0-9]+ failed|Server Version' > "$f.tmp"
  mv "$f.tmp" "$f"
}
export -f one
cut -f2 jobs.tsv | grep -E '^[0-9]+$' | sort -u | xargs -P4 -I{} bash -c 'one {}'
echo scanned >> scan.out
