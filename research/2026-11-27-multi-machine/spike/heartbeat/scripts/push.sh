#!/bin/sh
# Runs in the lead's sandbox: copies the scripts to host1 ~/b2/ and prepares data. Usage: sh push.sh
. /tmp/mm/spike/env.sh
S="ssh -i $SPIKE_KEY -o UserKnownHostsFile=$SPIKE_KNOWN"
cd "$(dirname "$0")"
tar cf - hb.py run_case.py prep_data.sh all.sh all_long.sh | $S cf@$SPIKE_HOST 'tar xf - -C ~/b2'
