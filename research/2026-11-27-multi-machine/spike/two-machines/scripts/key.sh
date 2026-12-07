#!/bin/sh
# Runs ON a machine, called by link-keys.sh.
#   key.sh primary|host      make the machine's link key, print its public key
#   key.sh admit <key...>    on <primary>: admit the host's public key
#   key.sh pin <key...>      on <host>: pin the primary's public key
set -eu
bin=/var/lib/aether/spike-bin
case $1 in
  primary) sudo "$bin/spike-primary" key --dir /var/lib/aether/spike-primary ;;
  host) sudo "$bin/spike-host" --dir /var/lib/aether/spike-host | sed 's/^host key: //' ;;
  admit) shift; echo "$*" | sudo tee /var/lib/aether/spike-primary/host_key.pub >/dev/null ;;
  pin) shift; echo "$*" | sudo tee /var/lib/aether/spike-host/primary_key.pub >/dev/null ;;
esac
