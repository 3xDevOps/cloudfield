#!/bin/sh
# Run from the lead's sandbox. Installs linkmon.py on the host and starts it
# as a systemd unit that measures the host's SSH connection to the primary's
# private address. The host makes its own key; the primary admits it for
# `cat` only. Usage: install-linkmon.sh <host-public> <primary-public> <primary-private>
set -eu
host=$1 primary=$2 private=$3
key=/tmp/mm/key/id_ed25519
opts="-o UserKnownHostsFile=/tmp/mm/key/known_hosts -o StrictHostKeyChecking=accept-new -i $key"
here=$(dirname "$0")

scp $opts "$here/linkmon.py" "cf@$host:/tmp/linkmon.py"
pub=$(ssh $opts "cf@$host" 'test -f ~/.ssh/link_ed25519 || ssh-keygen -q -t ed25519 -N "" -f ~/.ssh/link_ed25519; cat ~/.ssh/link_ed25519.pub')
ssh $opts "cf@$primary" "grep -qF '$pub' ~/.ssh/authorized_keys || echo 'command=\"cat\",no-port-forwarding,no-pty,no-agent-forwarding,no-X11-forwarding $pub' >> ~/.ssh/authorized_keys"
ssh $opts "cf@$host" "printf 'Host primary-link\n  HostName $private\n  User cf\n  IdentityFile ~/.ssh/link_ed25519\n  StrictHostKeyChecking accept-new\n' > ~/.ssh/config
sudo install -m 755 /tmp/linkmon.py /usr/local/bin/linkmon.py
sudo mkdir -p /var/log/linkmon && sudo chown cf /var/log/linkmon
sudo systemd-run --unit=linkmon --uid=cf --property=Restart=always --setenv=HOME=/home/cf /usr/bin/python3 /usr/local/bin/linkmon.py primary-link /var/log/linkmon/link.log
sleep 5; tail -3 /var/log/linkmon/link.log"
