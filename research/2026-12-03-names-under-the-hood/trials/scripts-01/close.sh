#!/bin/sh
# usage: close.sh <session id>...
set -u
for s in "$@"; do su - trial -c "cloudfield close $s --outcome abandoned < /dev/null"; done
