#!/bin/sh
# Runs as root on host1 or the primary. Removes the shaping made by shape.sh (restores the default mq root).
tc qdisc del dev eth0 root
tc qdisc show dev eth0 | head -3
