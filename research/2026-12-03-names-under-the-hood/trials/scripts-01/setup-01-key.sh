#!/bin/sh
set -eu
d=/tmp/nuh/trial1/run
umask 077
if [ ! -f "$d/key" ]; then ssh-keygen -q -t ed25519 -N '' -C trial-<run> -f "$d/key"; fi
chmod 600 "$d/key" "$d/key.pub"
ls -l "$d/key" "$d/key.pub" | awk '{print $1, $NF}'
