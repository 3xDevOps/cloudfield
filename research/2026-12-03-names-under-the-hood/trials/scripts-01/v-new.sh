#!/bin/sh
# usage: v-new.sh <title>; a new quiet VM session; its id goes to /root/trial/env-v.sh
set -u
cp /root/trial/quiet2.sh /home/trial/quiet2.sh
chown trial:trial /home/trial/quiet2.sh
id=$(su - trial -c "cd ~/quiet && cloudfield session $1 --workspace quiet --agent fake < /dev/null" | awk '/^session /{print $2}')
printf 'VSID=%s\nKEY=%s\n' "$id" "$id" > /root/trial/env-v.sh
echo "new session ${id:+started}"
