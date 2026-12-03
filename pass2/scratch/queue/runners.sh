#!/bin/bash
for j in 144165894615 144197182508 144220475121 144252506773; do
 gh api repos/3xDevOps/cloudfield/actions/jobs/$j --jq '[.id,.runner_name,.runner_group_name,.started_at,.completed_at,.name]|@tsv'
done
