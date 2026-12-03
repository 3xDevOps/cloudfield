#!/bin/sh
# Runs ON <primary>, with spike-serve running. Sends one command to the
# primary daemon and prints its answer. Commands (internal/spike/serve.go):
#   launch <vm> [-mem MiB] [-cpus n] [-remote-home]   create, boot, first ping
#   call [-kill-after ms] [-cut-after ms -cut-for ms] [-watch] <vm> <op>
#   destroy <vm> | exec <vm> <script> | ping <vm> | list | thaw-group
#   freeze-group | reattach | autothaw on|off | end <vm> | hold <vm> <s>
#   b3 -op create|boot|save|restore -mode cut|kill [-points f,f,...]
# Usage: ctl.sh <command> [args]
set -eu
sudo /var/lib/aether/spike-bin/spike-primary ctl "$@"
