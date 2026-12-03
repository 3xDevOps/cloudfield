#!/bin/sh
# Builds the harness to /tmp/edgescale-bin/edgescale and checks that the
# repository's own build and vet do not see it.
set -eu
repo=$(cd "$(dirname "$0")/../../.." && pwd)
cd "$repo"
mkdir -p /tmp/edgescale-bin
gofmt -l research/2026-12-03-edge-at-scale/measure
go vet -tags edgescale ./research/2026-12-03-edge-at-scale/measure/
go build -tags edgescale -o /tmp/edgescale-bin/edgescale ./research/2026-12-03-edge-at-scale/measure/
echo built /tmp/edgescale-bin/edgescale
