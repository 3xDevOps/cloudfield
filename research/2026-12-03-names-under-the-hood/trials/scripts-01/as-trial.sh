#!/bin/sh
# usage: as-trial.sh <script in /root/trial> [args...]
set -u
s=$1
shift
cp "/root/trial/$s" "/home/trial/$s"
chown trial:trial "/home/trial/$s"
su - trial -c "sh /home/trial/$s $*"
echo "exit $?"
