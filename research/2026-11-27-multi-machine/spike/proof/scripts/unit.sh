#!/bin/sh
# Runs in the lead's sandbox. Copies remote.sh to the test server machine,
# runs `remote.sh <step> [args]` there as user cf in a transient systemd unit
# (a dropped SSH session loses nothing), waits for it to end, then copies
# ~cf/verify/out from the machine into <outdir>/raw/ and scrubs host names
# and addresses to <server>. Uses the spike's h.sh (machine address in
# /tmp/mm/spike/a-host, key under /tmp/mm/key).
# Usage: unit.sh <outdir> <step> [args]
set -eu
here=$(cd "$(dirname "$0")" && pwd)
h="sh /tmp/mm/spike/out/a/scripts/h.sh"
out=$1; step=$2; shift 2
unit=cfverify-$step
mkdir -p "$out/raw"
$h -c "$here/remote.sh" /tmp/cfverify-remote.sh
$h "sudo systemctl reset-failed $unit 2>/dev/null; mkdir -p ~/verify; sudo systemd-run --quiet --unit=$unit --uid=cf --setenv=HOME=/home/cf --setenv=PATH=/usr/local/bin:/usr/bin:/bin --working-directory=/home/cf --property=StandardOutput=file:/home/cf/verify/$unit.log --property=StandardError=inherit sh /tmp/cfverify-remote.sh $step $*"
echo "started $unit on <server>; log ~cf/verify/$unit.log"
while [ "$($h "systemctl is-active $unit" 2>/dev/null)" = active ]; do sleep 15; done
$h "systemctl show -p Result $unit; tar -C ~/verify -cf /tmp/cfverify-out.tar out $unit.log"
$h -g /tmp/cfverify-out.tar /tmp/cfverify-out.tar
tar -xf /tmp/cfverify-out.tar -C "$out/raw"
rm /tmp/cfverify-out.tar
find "$out/raw" -type f | while read -r f; do
  perl -pi -e 's/mm-[a-z0-9]+-host\d/<server>/g; s/SHA256:[A-Za-z0-9+\/]{43}/SHA256:<fingerprint>/g; s/\b(?!127\.0\.0\.1\b|0\.0\.0\.0\b)(?:\d{1,3}\.){3}\d{1,3}\b/<server>/g; s/\x1b\[[0-9;?]*[a-zA-Z]//g; s/\r//g' "$f"
done
tail -5 "$out/raw/$unit.log"
