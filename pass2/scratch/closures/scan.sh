#!/bin/bash
# usage: scan.sh ; writes per-run results
cd /tmp/lead/scratch/closures
jq -r '.[]|select(.createdAt>"2026-12-03T05:40")|"\(.databaseId) \(.createdAt)"' /tmp/lead/scratch_mg.json > runs.txt
while read id ts; do
  gh run view -R 3xDevOps/cloudfield $id --log-failed > log_$id.txt 2>/dev/null
  echo "$id $ts lines=$(wc -l < log_$id.txt) noart=$(grep -c 'No artifacts found' log_$id.txt) edge=$(grep -c 'internal/edge/agent\|--- FAIL' log_$id.txt) $(grep -o -- '--- FAIL: [A-Za-z]*' log_$id.txt | sort -u | tr '\n' ' ')"
done < runs.txt
