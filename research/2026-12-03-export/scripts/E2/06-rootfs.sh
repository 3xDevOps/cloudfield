#!/bin/sh
# Root filesystem measurements: sizes, package lists, unowned files, changed conffiles.
# usage: 06-rootfs.sh <outdir>
set -u
out=$1
here=$(dirname "$0")
mkdir -p "$out"
echo "== du -x by top-level directory (KiB)"
for d in /usr /var /etc /opt /home /srv /boot /media /mnt /lost+found; do
  sudo -n du -sxk "$d" 2>/dev/null
done
echo "== du -x / total (KiB)"
sudo -n du -sxk / 2>/dev/null
echo "== du -x /usr/local/* /opt/* (KiB)"
sudo -n du -sxk /usr/local/* /opt/* 2>/dev/null | sort -rn
echo "== package lists"
dpkg-query -W -f '${Package}\t${Version}\n' | sort > "$out/dpkg-here.txt"
dpkg-query -W -f '${Package}\n' | sort > "$out/dpkg-here-names.txt"
apt-mark showmanual | sort > "$out/manual-here.txt"
wc -lc "$out/dpkg-here.txt" "$out/dpkg-here-names.txt" "$out/manual-here.txt"
echo "installed size sum (KiB): $(dpkg-query -W -f '${Installed-Size}\n' | awk '{s+=$1} END {print s}')"
echo "== unowned files"
python3 -I "$here/unowned.py" --list "$out/unowned-here.txt"
echo "== dpkg --verify (changed files of packages)"
sudo -n dpkg --verify > "$out/dpkg-verify.txt" 2>&1
wc -l < "$out/dpkg-verify.txt"
awk '{print $2}' "$out/dpkg-verify.txt" | sort | uniq -c
grep " c " "$out/dpkg-verify.txt" | head -20
echo "missing: $(grep -c '^missing' "$out/dpkg-verify.txt")"
grep -v '^missing' "$out/dpkg-verify.txt" | head -20
echo "== conffiles known to dpkg"
dpkg-query -W -f '${Conffiles}\n' | grep -c .
