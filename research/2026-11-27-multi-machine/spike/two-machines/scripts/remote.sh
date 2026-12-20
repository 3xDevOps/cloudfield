#!/bin/sh
# Runs in the lead's sandbox. Copies one script of this directory to a test
# machine and runs it there. The addresses come from the environment, so
# none is written in this directory:
#   SPIKE_PRIMARY, SPIKE_HOST   public addresses
#   SPIKE_KEY, SPIKE_KNOWN      SSH key and known_hosts file
# Usage: remote.sh primary|host <script> [arguments]
set -eu
case $1 in
  primary) addr=$SPIKE_PRIMARY ;;
  host) addr=$SPIKE_HOST ;;
  *) echo "usage: remote.sh primary|host <script> [arguments]" >&2; exit 2 ;;
esac
script=$2
shift 2
opts="-i $SPIKE_KEY -o UserKnownHostsFile=$SPIKE_KNOWN -o ConnectTimeout=15 -o ServerAliveInterval=15"
scp -q $opts "$(dirname "$0")/$script" "${SPIKE_USER:-cf}@$addr:/tmp/$script"
# ssh joins its arguments into one line for the remote shell: quote each so
# the remote shell sees them as given.
cmd="sh /tmp/$script"
for a in "$@"; do
  cmd="$cmd '$(printf %s "$a" | sed "s/'/'\\\\''/g")'"
done
ssh $opts "${SPIKE_USER:-cf}@$addr" "$cmd"
