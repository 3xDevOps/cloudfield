#!/bin/bash
cd /tmp/lead/queue
for n in $(jq -r '.[].headBranch' /tmp/lead/scratch/queue/runs.json | sed 's/.*pr-\([0-9]*\)-.*/\1/' | sort -un); do
  gh api --paginate repos/3xDevOps/cloudfield/issues/$n/timeline --jq '.[]|select(.event=="head_ref_force_pushed" or .event=="committed" or .event=="added_to_merge_queue" or .event=="removed_from_merge_queue" or .event=="merged")|[.event,(.created_at // .committer.date // .author.date),(.sha[0:8]//"")]|@tsv' > tl-$n.tsv 2>/dev/null
done
