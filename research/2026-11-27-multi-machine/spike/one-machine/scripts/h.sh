#!/bin/sh
# Runs in the lead's sandbox. Runs a command, or a local script file, on the
# track A machine. Needs SPIKE_HOST (the machine's public address), SPIKE_KEY
# and SPIKE_KNOWN_HOSTS, or the files the lead's sandbox keeps under /tmp/mm.
# Usage: h.sh '<command>'            run a command as cf
#        h.sh -f <script> [args]     copy a script to the machine and run it with sudo sh
#        h.sh -u <script> [args]     the same, as cf without sudo
#        h.sh -c <local> <remote>    copy a file to the machine
#        h.sh -g <remote> <local>    copy a file from the machine
set -eu
host=${SPIKE_HOST:-$(cat /tmp/mm/spike/a-host)}
key=${SPIKE_KEY:-/tmp/mm/key/id_ed25519}
kh=${SPIKE_KNOWN_HOSTS:-/tmp/mm/key/known_hosts}
opts="-i $key -o UserKnownHostsFile=$kh -o ServerAliveInterval=15 -o ConnectTimeout=20"
case "${1:-}" in
-f|-u)
  mode=$1; script=$2; shift 2
  name=$(basename "$script")
  scp -q $opts "$script" "cf@$host:/tmp/spike-$name"
  if [ "$mode" = -f ]; then
    ssh $opts "cf@$host" "sudo sh /tmp/spike-$name $*"
  else
    ssh $opts "cf@$host" "sh /tmp/spike-$name $*"
  fi ;;
-c) scp -q $opts "$2" "cf@$host:$3" ;;
-g) scp -q $opts "cf@$host:$2" "$3" ;;
*) ssh $opts "cf@$host" "$@" ;;
esac
