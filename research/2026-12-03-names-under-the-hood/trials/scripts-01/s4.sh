#!/bin/sh
set -u
mkdir -p /root/trial/bin
cp /bin/echo /root/trial/bin/cloudfield-server
ln -sf cloudfield-server /root/trial/bin/aether-link
systemd-run --unit=trial-comm-$1 --wait /root/trial/bin/cloudfield-server trial-direct
systemd-run --unit=trial-comm-link-$1 --wait /root/trial/bin/aether-link trial-link
sleep 1
journalctl -u trial-comm-$1 -u trial-comm-link-$1 -o json --no-pager | jq -r 'select(.MESSAGE|tostring|startswith("trial-")) | .MESSAGE + " _COMM=" + ._COMM + " SYSLOG_IDENTIFIER=" + .SYSLOG_IDENTIFIER + " _SYSTEMD_UNIT=" + ._SYSTEMD_UNIT'
echo "== by the real name (aether-server)"
journalctl -u aether-server -n 2 --no-pager | cut -c1-160
echo "== by the alias (cloudfield-server)"
journalctl -u cloudfield-server -n 2 --no-pager | cut -c1-160
journalctl -u aether-server -o json -n 1 --no-pager | jq -r '._COMM + " " + .SYSLOG_IDENTIFIER + " " + ._SYSTEMD_UNIT'
journalctl -u cloudfield-server -o json -n 1 --no-pager | jq -r '._COMM + " " + .SYSLOG_IDENTIFIER + " " + ._SYSTEMD_UNIT'
pid=$(systemctl show -p MainPID --value aether-server)
ps -o comm=,args= -p "$pid"
top -b -n1 -w 512 -p "$pid" | tail -n 1
echo "pgrep -x cloudfield-serv: $(pgrep -x cloudfield-serv)"
echo "pgrep -x aether-server: $(pgrep -x aether-server)"
echo "pgrep -f /usr/local/bin/cloudfield-server: $(pgrep -f /usr/local/bin/cloudfield-server)"
rm /root/trial/bin/cloudfield-server
rm /root/trial/bin/aether-link
