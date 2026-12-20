#!/bin/sh
# Runs in the lead's sandbox (needs /tmp/mm/spike/env.sh). Creates a new key on host1, admits it on the primary
# for user cf, and prepares the output directories. Usage: sh setup.sh
. /tmp/mm/spike/env.sh
S="ssh -i $SPIKE_KEY -o UserKnownHostsFile=$SPIKE_KNOWN"
$S cf@$SPIKE_HOST 'mkdir -p ~/b2 && rm -f ~/b2/key ~/b2/key.pub && ssh-keygen -q -t ed25519 -N "" -C spike-b2 -f ~/b2/key'
$S cf@$SPIKE_HOST 'cat ~/b2/key.pub' > /tmp/mm/spike/out/b2/.pub
$S cf@$SPIKE_PRIMARY 'sudo mkdir -p /var/lib/aether/spike-b2 && sudo chown cf /var/lib/aether/spike-b2 && cat >> ~/.ssh/authorized_keys' < /tmp/mm/spike/out/b2/.pub
rm /tmp/mm/spike/out/b2/.pub
$S cf@$SPIKE_HOST "ssh -i ~/b2/key -o UserKnownHostsFile=~/b2/known_hosts -o StrictHostKeyChecking=accept-new -o BatchMode=yes cf@$SPIKE_PRIMARY_PRIVATE 'echo ok; df -h /var/lib/aether | tail -1'"
$S cf@$SPIKE_HOST 'df -h /var/lib/aether | tail -1; nproc'
