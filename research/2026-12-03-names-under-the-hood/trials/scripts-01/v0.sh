#!/bin/sh
# wait for the save (at most 8 minutes), then record what the saved VM names
set -u
. /root/trial/env.sh
d=/var/lib/aether/vm/$KEY
i=0
until [ -f "$d/snapshot/config.json" ] && ! systemctl is-active -q "aether-vm-$KEY.service"; do i=$((i+1)); if [ $i -gt 96 ]; then echo "no save after 8 minutes"; ls -la "$d"; exit 1; fi; sleep 5; done
echo "saved after about $((i*5))s"
su - trial -c "cloudfield sessions $VSID" | head -n 8
mkdir -p "$TRIAL/v0"
ls -la "$d" > "$TRIAL/v0/dir.txt"
cat "$TRIAL/v0/dir.txt"
cp "$d/vm.json" "$d/launch.json" "$TRIAL/v0/"
jq -r '.disks[].path' "$d/snapshot/config.json" > "$TRIAL/v0/snapshot-disks.txt"
ls -l "$d"/vsock.sock_* > "$TRIAL/v0/vsock.txt" 2>&1
while read -r f; do qemu-img info -U --output=json "$f" | jq -r '.filename + " backing " + (.["backing-filename"] // "none")'; done < "$TRIAL/v0/snapshot-disks.txt" > "$TRIAL/v0/backing.txt"
cat "$TRIAL/v0/snapshot-disks.txt" "$TRIAL/v0/vsock.txt" "$TRIAL/v0/backing.txt"
grep -c /var/lib/aether/ "$TRIAL/v0/vm.json" "$TRIAL/v0/launch.json" "$TRIAL/v0/snapshot-disks.txt" "$TRIAL/v0/vsock.txt" "$TRIAL/v0/backing.txt"
grep -o '/var/lib/aether/[^"]*' "$d/snapshot/config.json" | sort -u
jq -c '{reveal, home, shares}' "$d/launch.json" 2>/dev/null | cut -c1-600
