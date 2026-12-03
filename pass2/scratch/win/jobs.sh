#!/bin/bash
# For each failed merge_group run, list failed jobs; fetch logs of failed windows jobs.
out=/tmp/lead/scratch/win
for id in $(python3 -c "import json;[print(x['databaseId']) for x in json.load(open('$out/runs.json'))]"); do
  gh api "repos/3xDevOps/cloudfield/actions/runs/$id/jobs?per_page=100&filter=latest" --paginate \
    --jq '.jobs[] | select(.conclusion=="failure") | "\(.id)\t\(.name)"' | while IFS=$'\t' read -r jid name; do
    echo "$id $jid $name"
    case "$name" in
      *indows*) [ -s "$out/job-$jid.log" ] || gh run view --job "$jid" -R 3xDevOps/cloudfield --log > "$out/job-$jid.log" 2>&1 ;;
    esac
  done
done
