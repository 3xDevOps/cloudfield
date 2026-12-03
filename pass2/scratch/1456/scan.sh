#!/bin/bash
# Finishes the job list, then streams each dashboard-e2e log and keeps only lines that matter.
set -u
cd /tmp/lead/scratch/1456
mkdir -p hits
cut -f1 jobs.tsv | sort -u > listed.txt
grep -vxFf listed.txt runids.txt > todo.txt || true
while read -r run; do
  gh api "repos/3xDevOps/cloudfield/actions/runs/$run/jobs?per_page=100" --paginate \
    --jq '.jobs[] | select(.name|test("dashboard-e2e")) | [.id, .name, .conclusion, .started_at, .runner_name] | @tsv' \
    | sed "s/^/$run\t/" >> jobs.tsv
done < todo.txt
echo "jobs $(wc -l < jobs.tsv)"
while IFS=$'\t' read -r run id name concl started runner; do
  [ -n "$id" ] || continue
  f="hits/$id.txt"
  [ -e "$f" ] && continue
  gh api --allow-escape-sequences "repos/3xDevOps/cloudfield/actions/jobs/$id/logs" 2>/dev/null \
    | grep -aE 'ERR_NETWORK_CHANGED|watches-durability|flaky|[0-9]+ passed|[0-9]+ failed|Server Version|watches-durab' > "$f.tmp"
  mv "$f.tmp" "$f"
done < jobs.tsv
echo scanned
