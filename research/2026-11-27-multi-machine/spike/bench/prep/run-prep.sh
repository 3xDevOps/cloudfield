#!/bin/sh
# Run from the lead's sandbox: prepares one machine. Usage: run-prep.sh <public-address>
set -eu
opts="-o UserKnownHostsFile=/tmp/mm/key/known_hosts -o StrictHostKeyChecking=accept-new -i /tmp/mm/key/id_ed25519"
scp -q $opts "$(dirname "$0")/prep.sh" "cf@$1:/tmp/prep.sh"
ssh $opts "cf@$1" "sudo sh /tmp/prep.sh" 2>&1 | tail -4
