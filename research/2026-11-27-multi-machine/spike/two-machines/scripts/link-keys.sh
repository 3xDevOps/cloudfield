#!/bin/sh
# Runs in the lead's sandbox, with the environment remote.sh needs. Has each
# machine make its link key and gives each the other's PUBLIC key: the host
# pins the primary's, the primary admits the host's. Private keys stay on
# the machine that made them.
# Usage: link-keys.sh
set -eu
here=$(dirname "$0")
p=$(sh "$here/remote.sh" primary key.sh primary)
h=$(sh "$here/remote.sh" host key.sh host)
sh "$here/remote.sh" primary key.sh admit "$h"
sh "$here/remote.sh" host key.sh pin "$p"
