#!/bin/sh
# Runs ON the test server as cf (h.sh -u after-restore-check.sh <since-epoch>).
# After restore-main.sh: shows W still working, the server's warnings since
# the restore, and leftovers of sessions the restored database does not know;
# then closes this proof's W and S so the next proof starts clean.
set -u
ids=$HOME/verify/ids
w=$(cat "$ids/W"); s=$(cat "$ids/S"); n=$(cat "$ids/N")
echo "W ticks.log: $(cloudfield ssh "$w" 'tail -1 /workspace/ticks.log' 2>&1)"
echo "N ($n) in restored database: $(sudo sqlite3 -readonly /var/lib/aether/aether.db "select count(*) from runs where id = '$n'")"
echo "N leftovers: $(sudo ls -d /var/lib/aether/checkouts/$n* /var/lib/aether/scheduler/*/$n* 2>/dev/null | tr '\n' ' ')"
echo "warnings since restore:"
sudo journalctl -u aether-server --since "@$1" --no-pager -o cat | grep -E ' (WARN|ERROR) ' | cut -c1-300
for r in "$w" "$s"; do cloudfield close "$r" --outcome abandoned --force 2>&1; done
sleep 5
cloudfield sessions 2>&1 | head -4
systemctl is-active aether-server
