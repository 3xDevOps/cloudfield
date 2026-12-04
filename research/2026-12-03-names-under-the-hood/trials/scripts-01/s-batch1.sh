#!/bin/sh
# S3, S4 on the installed layout, S5, S6, S7, P1, F1, each followed by its cleanup.
set -u
cd /root/trial
for c in "s3.sh" "s3-clean.sh installed" "s4.sh installed" "s5.sh" "s5-clean.sh" "s6.sh" "s6-clean.sh" "s7.sh" "s7-clean.sh" "p1.sh" "p1-clean.sh" "f1.sh" "f1-clean.sh"; do
	echo "######## $c"
	sh /root/trial/$c 2>&1
done
echo "######## batch1 done"
