#!/bin/bash
cd /tmp/lead/queue
R=3xDevOps/cloudfield
: > /tmp/lead/scratch/queue/jobs.tsv
for id in $(jq -r '.[].databaseId' /tmp/lead/scratch/queue/runs.json); do
  gh run view $id -R $R --json jobs > run-$id.json 2>/dev/null
  jq -r --arg id $id '.jobs[]|select(.conclusion=="failure" or .conclusion=="cancelled" or .conclusion=="timed_out")|[$id,.databaseId,.name,.conclusion,.startedAt,.completedAt,(.steps|map(select(.conclusion=="failure")|.name)|join("|"))]|@tsv' run-$id.json >> /tmp/lead/scratch/queue/jobs.tsv
done
while IFS=$'\t' read -r run job name concl s c steps; do
  [ "$concl" = failure ] || continue
  [ -s log-$job.txt ] || gh run view --job $job -R $R --log-failed > log-$job.txt 2>&1
done < /tmp/lead/scratch/queue/jobs.tsv
