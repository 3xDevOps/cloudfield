#!/bin/sh
# Runs in the lead's sandbox, like b7.sh. Whether an ended VM can be ended
# without thawing the group: with the group frozen (spike-host
# freeze-group, the link up), kill b7-x's processes through its unit's
# cgroup.kill instead of the engine's stop, and watch the group's freeze;
# then the primary thaws the group and b7-y answers. Usage: b7-kill.sh
set -eu
here=$(dirname "$0")
r() { sh "$here/remote.sh" "$@"; }
ctl() { r primary ctl.sh "$@"; }
log() { echo "== $(date -u +%H:%M:%S) $*"; }
ctl launch b7-x
ctl launch b7-y
r host b7-host.sh sampler 120
sleep 2
r host b7-host.sh freeze
sleep 2
r host b7-host.sh state b7-x b7-y
r host b7-host.sh cgkill b7-x
r host b7-host.sh state b7-x b7-y
r host b7-host.sh journal "-2min" "now" aether-vm-b7-x.service
log "the primary: list, then thaw"
ctl list | grep -o '"key":"b7-x"[^}]*}[^}]*}' || true
ctl thaw-group
r host b7-host.sh state b7-x b7-y
ctl ping b7-y
r host b7-host.sh log | head -8
ctl destroy b7-x || true
ctl destroy b7-y
