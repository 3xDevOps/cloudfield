#!/bin/sh
# Runs ON <primary>. B7: the automatic reattach's log (times are UTC).
sudo tail -n "${1:-12}" /var/lib/aether/spike-primary/reattach.log
