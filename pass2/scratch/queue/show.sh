#!/bin/bash
# usage: show.sh jobid pattern [after] [before]
cd /tmp/lead/queue
grep -a -m1 -n -B${4:-2} -A${3:-8} -E -- "$2" log-$1.txt | sed -E 's/^([0-9]+[-:])[^\t]*\t[^\t]*\t20[0-9-]+T[0-9:.]+Z /\1/' | cut -c1-320
