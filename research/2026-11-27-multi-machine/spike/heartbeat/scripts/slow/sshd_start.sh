#!/bin/sh
# Runs on the primary as cf. Usage: sshd_start.sh <private-address>. A second sshd on 2222 for the slow-link run; port 22 untouched.
sudo systemd-run --unit=spike-b2-sshd /usr/sbin/sshd -D -p 2222 -o ListenAddress=$1 -o PidFile=/run/sshd-b2.pid
sleep 1
ss -ltn | grep 2222
