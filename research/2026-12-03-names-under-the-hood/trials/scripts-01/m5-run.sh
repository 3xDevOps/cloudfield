#!/bin/sh
# usage: m5-run.sh <variant k>...  e.g. m5-run.sh m2:4 m2:6; one reboot per pair on kvm
d=/tmp/nuh/trial1/run
ip=$(cat "$d/kvm.ip")
o="-i $d/key -o UserKnownHostsFile=$d/known_hosts -o ConnectTimeout=10 -o LogLevel=ERROR"
for p in "$@"; do
	v=${p%%:*}
	k=${p##*:}
	if [ "$v" = m3 ]; then sh "$d/setup-run-remote.sh" kvm m-prep.sh none "m5-pre-$v-$k"; else sh "$d/setup-run-remote.sh" kvm m-prep.sh fstab "m5-pre-$v-$k"; fi
	sh "$d/setup-run-remote.sh" kvm m5-pre.sh "$v" "$k"
	sleep 30
	i=0
	until ssh $o "trialadmin@$ip" true 2>/dev/null; do i=$((i+1)); if [ $i -gt 40 ]; then echo "host did not come back"; exit 1; fi; sleep 10; done
	sleep 20
	sh "$d/setup-run-remote.sh" kvm m5-post.sh
done
echo M5-DONE
