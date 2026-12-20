#!/bin/sh
# M3 (no fstab line) for k 1..6 early no/yes, then M4 (mount unit) kept and removed
set -u
mkdir -p /root/trial/m3-logs /root/trial/m4-logs
cd /root/trial/m3-logs
sh /root/trial/m-prep.sh none > prep.log 2>&1
for e in no yes; do
	for k in 1 2 3 4 5 6; do
		sh /root/trial/m3.sh $k $e yes > m3-$k-$e.log 2>&1
		sh /root/trial/m-prep.sh none m3-$k-$e > reset-$k-$e.log 2>&1
	done
done
cd /root/trial/m4-logs
for how in keep remove; do
	sh /root/trial/m-prep.sh unit m4-pre-$how > prep-$how.log 2>&1
	sh /root/trial/m4.sh $how > m4-$how.log 2>&1
done
sh /root/trial/m-prep.sh fstab m4-final > reset-final.log 2>&1
echo ALL-DONE > /root/trial/m4-logs/done
