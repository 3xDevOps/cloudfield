#!/bin/sh
for b in old fix; do
  for d in 1 ""; do
    echo "== $b delay=$d"
    sudo env SCRATCH_RELEASE_DELAY=$d /tmp/lead/scratch/1594-refute/$b.test -test.run '^TestScratchTornLogin$' -test.count 2 -test.v 2>&1 | grep -E "reads=|torn:|^--- " | head -12
  done
done
