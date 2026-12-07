#!/bin/sh
# usage: r.sh <host short name> <remote script under run/remote> [args...]
# copies every file in run/remote to /root/trial on the host, then runs the script as root
set -u
d=/tmp/nuh/trial1/run
h=$1
s=$2
shift 2
ip=$(cat "$d/$h.ip")
o="-i $d/key -o UserKnownHostsFile=$d/known_hosts -o StrictHostKeyChecking=accept-new -o ConnectTimeout=20 -o ServerAliveInterval=30 -o LogLevel=ERROR"
tar -C "$d/remote" -cf - . | ssh $o "trialadmin@$ip" 'sudo mkdir -p /root/trial && sudo tar -C /root/trial -xf - && sudo chmod -R go-rwx /root/trial'
ssh $o "trialadmin@$ip" sudo sh "/root/trial/$s" "$@" 2>&1 | sed "s/$ip/<ip>/g"
