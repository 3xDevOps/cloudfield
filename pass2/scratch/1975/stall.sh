#!/bin/sh
# fsync latency of small O_DSYNC writes, alone and while another file is
# being written without sync (dirty data in the same ext4 journal)
d=/tmp/wt-scripts/1975r
uptime
echo "alone:"
dd if=/dev/zero of=$d/small bs=4k count=50 oflag=dsync 2>&1 | tail -1
dd if=/dev/zero of=$d/big bs=1M count=256 2>/dev/null &
bg=$!
echo "with 256 MiB dirty writer:"
dd if=/dev/zero of=$d/small bs=4k count=50 oflag=dsync 2>&1 | tail -1
wait $bg
sync
rm -f $d/big
rm -f $d/small
