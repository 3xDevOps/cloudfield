#!/bin/bash
cd /tmp/lead/queue
R=3xDevOps/cloudfield
for n in $(jq -r '.[].headBranch' /tmp/lead/scratch/queue/runs.json | sed 's/.*pr-\([0-9]*\)-.*/\1/' | sort -un); do
  gh pr view $n -R $R --json number,state,mergedAt,headRefOid,commits,title > pr-$n.json 2>/dev/null
  jq -r '"PR \(.number) \(.state) \(.mergedAt) head=\(.headRefOid[0:10]) ncommits=\(.commits|length)"' pr-$n.json
done > /tmp/lead/scratch/queue/prs.txt
for f in log-*.txt; do
  echo "=== $f ($(wc -l < $f) lines)"
  grep -aE -- '--- FAIL|^FAIL|FAIL	|panic:|DATA RACE|shutdown signal|No artifacts found|timed out|Timeout|✘|  [0-9]+\) |Error:|exit code' $f | sed 's/^[^	]*	[^	]*	//' | cut -c1-260 | sort | uniq -c | sort -rn | head -12
done > /tmp/lead/scratch/queue/grep.txt
