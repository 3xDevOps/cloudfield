#!/bin/sh
# Machine B: one run of the load generator. Arguments are lg's flags, such as
#   sh lg.sh -n 2000 -members 5 -clients-per-server 4.8 -disk data -mode kill
# Environment: EDGE_ADDR (A's private address), SRC_BASE (first of the 128
# secondary addresses), OUT (output directory), NAME (output file name), EDGE_LABEL.
set -u
ulimit -n 1048576
exec /opt/edgescale/edgescale lg \
	-ctl "ssh -i $HOME/.ssh/id_ed25519 -o StrictHostKeyChecking=no azureuser@$EDGE_ADDR sudo /opt/edgescale/edge-ctl.sh" \
	-origin "http://$EDGE_ADDR:8080" -src-base "$SRC_BASE" -src-count 128 \
	-out "${OUT:-/tmp/out}" -name "${NAME:-lg}" -edge-label "${EDGE_LABEL:-}" "$@"
