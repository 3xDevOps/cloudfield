#!/bin/sh
# Runs in the lead's sandbox, with the environment remote.sh needs, after a
# commit on the prototype branch. Pushes it, rebuilds on both machines and
# restarts spike-serve on <primary> and spike-host on <host>.
# Usage: redeploy.sh [norestart]
set -eu
here=$(dirname "$0")
git -C /tmp/mm/spike/wt-b push -q origin spike/multi-machine-prototype
sh "$here/remote.sh" primary setup-machine.sh >/tmp/mm/spike/setup-primary.log 2>&1 &
sh "$here/remote.sh" host setup-machine.sh >/tmp/mm/spike/setup-host.log 2>&1
wait
head -n 1 /tmp/mm/spike/setup-primary.log /tmp/mm/spike/setup-host.log
sh "$here/remote.sh" primary start-serve.sh
sh "$here/remote.sh" host start-host.sh "$SPIKE_PRIMARY_PRIVATE" "$@"
