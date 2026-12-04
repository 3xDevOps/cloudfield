#!/bin/sh
set -u
d=/tmp/nuh/trial1/run
az resource list -g <group> -o table > "$d/group-before.txt" 2>&1
echo "exit $?"
az resource list -g <group> --query '[].{name:name,type:type}' -o tsv > "$d/group-before-nametype.tsv" 2>&1
wc -l "$d/group-before-nametype.tsv"
