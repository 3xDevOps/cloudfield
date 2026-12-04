#!/bin/sh
# usage: poll.sh <host> <remote file> <max seconds>; waits until the file exists on the host
d=/tmp/nuh/trial1/run
ip=$(cat "$d/$1.ip")
o="-i $d/key -o UserKnownHostsFile=$d/known_hosts -o ConnectTimeout=20 -o LogLevel=ERROR"
end=$(( $(date +%s) + $3 ))
until ssh $o "trialadmin@$ip" sudo test -e "$2"; do
	if [ "$(date +%s)" -gt "$end" ]; then echo "not yet: $2"; exit 1; fi
	sleep 20
done
echo "present: $2"
