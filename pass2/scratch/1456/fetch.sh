#!/bin/bash
# Lists dashboard-e2e jobs for each merge_group run in runs.json and saves the log grep hits.
set -u
cd /tmp/lead/scratch/1456
mkdir -p logs
python3 -I -c "import json;[print(x['databaseId']) for x in json.load(open('runs.json')) if x['conclusion'] in ('success','failure')]" > runids.txt
: > jobs.tsv
while read -r run; do
  gh api "repos/3xDevOps/cloudfield/actions/runs/$run/jobs?per_page=100" --paginate \
    --jq '.jobs[] | select(.name|test("dashboard-e2e")) | [.id, .name, .conclusion, .started_at, .runner_name] | @tsv' \
    | sed "s/^/$run\t/" >> jobs.tsv
done < runids.txt
wc -l jobs.tsv
while IFS=$'\t' read -r run id name concl started runner; do
  f="logs/$id.log"
  [ -s "$f" ] || gh api "repos/3xDevOps/cloudfield/actions/jobs/$id/logs" > "$f" 2>/dev/null
done < jobs.tsv
echo done
