#!/bin/bash
# Downloads playwright-results for each flaky/failed job and keeps only the error-context files.
set -u
cd /tmp/lead/scratch/1456
mkdir -p ctx
while read -r id; do
  line=$(grep -P "\t$id\t" jobs.tsv | head -1)
  run=$(echo "$line" | cut -f1)
  shard=$(echo "$line" | grep -oE '\(([0-9])/3\)' | tr -dc 0-9 | head -c1)
  out="ctx/$id"
  [ -d "$out" ] && continue
  tmp=$(mktemp -d /tmp/lead/scratch/1456/dl.XXXX)
  gh run download "$run" -R 3xDevOps/cloudfield -n "playwright-results-$shard" -D "$tmp" >/dev/null 2>&1
  mkdir -p "$out"
  find "$tmp" -name error-context.md | while read -r e; do cp "$e" "$out/$(basename "$(dirname "$e")").md"; done
  rm -r "$tmp"
done < flakyjobs.txt
echo artsdone
