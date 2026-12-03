#!/bin/bash
# Downloads playwright-results for the jobs in ff.txt and counts net:: errors inside every trace.zip.
set -u
cd /tmp/lead/scratch/1456
mkdir -p tr
while read -r id; do
  line=$(grep -P "\t$id\t" jobs.tsv | head -1)
  run=$(echo "$line" | cut -f1)
  shard=$(echo "$line" | grep -oE '\(([0-9])/3\)' | tr -dc 0-9 | head -c1)
  tmp=$(mktemp -d /tmp/lead/scratch/1456/dl.XXXX)
  gh run download "$run" -R 3xDevOps/cloudfield -n "playwright-results-$shard" -D "$tmp" >/dev/null 2>&1
  find "$tmp" -name trace.zip | while read -r z; do
    n=$(basename "$(dirname "$z")")
    hits=$(unzip -p "$z" 2>/dev/null | grep -aoE 'net::ERR_[A-Z_]+' | sort | uniq -c | tr '\n' ' ')
    echo "$id $n $hits"
  done >> tr/summary.txt
  rm -r "$tmp"
done < "${1:-ff.txt}"
echo tracesdone
