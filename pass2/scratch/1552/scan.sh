#!/bin/bash
while read id sha rest; do
  jobs=$(gh run view "$id" -R 3xDevOps/cloudfield --json jobs -q '.jobs[]|select(.conclusion=="failure")|.databaseId')
  for j in $jobs; do
    n=$(gh run view -R 3xDevOps/cloudfield --job "$j" --log 2>/dev/null | grep -c "DoesNotWaitForItsRemoval")
    echo "$id $sha job $j hits=$n"
  done
done < /tmp/lead/scratch_1552_runs.txt
