#!/bin/bash
# Put the run's mock agent into tina's server-side home, as cfv.ts does for the first member.
set -euo pipefail
run=$1 id=$2
sudo mkdir -p "$run/data/homes/$id/.local/bin"
sudo cp "$run/bin/acp-mock" "$run/data/homes/$id/.local/bin/acp-mock"
sudo chmod 755 "$run/data/homes/$id/.local/bin/acp-mock"
