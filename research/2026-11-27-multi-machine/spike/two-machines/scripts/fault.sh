#!/bin/sh
# Runs ON <primary>. The "cut the link now" command and its relatives; they
# act on the prototype's own port only, never on port 22.
#   fault.sh delay <ms>   add a delay each way
#   fault.sh stall        keep the connections, pass nothing
#   fault.sh cut          close every connection and refuse new ones
#   fault.sh heal         end a stall or a cut (the delay stays)
#   fault.sh status
set -eu
/var/lib/aether/spike-bin/spike-primary proxyctl "$@"
