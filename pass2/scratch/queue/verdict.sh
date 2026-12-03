#!/bin/bash
cd /tmp/lead/queue
jq -r '.[]|[.databaseId,.createdAt,(.headBranch|sub(".*pr-";"")|sub("-.*";""))]|@tsv' /tmp/lead/scratch/queue/runs.json | sort -k3,3n -k2,2 | while IFS=$'\t' read id t n; do
  later=$(awk -F'\t' -v t="$t" '($1=="head_ref_force_pushed" || $1=="committed") && $2>t {c++} END{print c+0}' tl-$n.tsv)
  merged=$(awk -F'\t' '$1=="merged"{print $2}' tl-$n.tsv)
  echo -e "$id\t$t\tPR$n\tpush_events_after_run=$later\tmerged=${merged:-no}"
done
