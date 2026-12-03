#!/bin/sh
# Layout H, then S2, S3 and S4 on it, then undo.
set -u
cd /root/trial
for c in "layout-h.sh" "s2.sh" "s3.sh" "s3-clean.sh h" "s4.sh h" "layout-h-undo.sh"; do
	echo "######## $c"
	sh /root/trial/$c 2>&1
done
echo "######## batch2 done"
