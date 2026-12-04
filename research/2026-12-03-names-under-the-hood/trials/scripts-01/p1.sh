#!/bin/sh
set -u
useradd --system --no-create-home --shell /usr/sbin/nologin trialomp
systemd-run --unit=trial-broker --uid=trialomp sleep 600
sleep 1
pgrep -u trialomp
usermod -l trialomp2 trialomp
echo "usermod exit $?"
groupmod -n trialomp2 trialomp
echo "groupmod exit $?"
getent passwd trialomp trialomp2
getent group trialomp trialomp2
ps -o user=,group=,pid= -p $(systemctl show -p MainPID --value trial-broker)
systemctl stop trial-broker
usermod -l trialomp2 trialomp
echo "usermod after stop exit $?"
getent passwd trialomp trialomp2
getent group trialomp trialomp2
