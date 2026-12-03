#!/bin/bash
# For each job with a flaky or failed test, keeps the summary block and every net:: error line.
set -u
cd /tmp/lead/scratch/1456
mkdir -p flaky
one() {
  id=$1
  f="flaky/$id.txt"
  [ -s "$f" ] && return 0
  gh api --allow-escape-sequences "repos/3xDevOps/cloudfield/actions/jobs/$id/logs" 2>/dev/null \
    | sed 's/\x1b\[[0-9;]*m//g' \
    | grep -aE 'net::ERR|✘|flaky$|failed$|^\S+Z +\[(chromium|mobile)\] ›|Error:' > "$f.tmp"
  mv "$f.tmp" "$f"
}
export -f one
xargs -P4 -I{} bash -c 'one {}' < flakyjobs.txt
echo flakydone
