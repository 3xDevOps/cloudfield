#!/bin/sh
# Summarizes one edge child's log (they are too large to keep): enrollments
# accepted and refused per minute, refusal reasons, and, when the log holds
# a SIGQUIT goroutine dump, what the goroutines were waiting in.
# usage: logsummary.sh /tmp/edgescale-logs/<name>.edge.log
f=$1
echo "log: $(basename "$f")"
echo "servers enrolled (lines): $(grep -c 'relay: server enrolled' "$f")"
echo "enrollments refused (lines): $(grep -c 'relay: enrollment refused' "$f")"
echo
echo "per minute: enrolled refused"
for m in $(grep -o '^2026/12/03 [0-9:]\{5\}' "$f" | sort -u | cut -d' ' -f2); do
	e=$(grep -c "^2026/12/03 $m:.. INFO relay: server enrolled" "$f")
	r=$(grep -c "^2026/12/03 $m:.. INFO relay: enrollment refused" "$f")
	echo "$m $e $r"
done
echo
echo "refusal reasons (server ids and addresses removed):"
grep 'enrollment refused' "$f" | sed 's/.*error=//; s/of [a-z0-9]\{26\}/of <id>/g; s/server [a-z0-9]\{26\}/server <id>/g; s/[0-9.]*:[0-9]*->[0-9.]*:[0-9]*/<addr>/g' |
	cut -c1-150 | sort | uniq -c | sort -rn | head -8
if grep -q '^goroutine ' "$f"; then
	echo
	echo "goroutine dump: $(grep -c '^goroutine ' "$f") goroutines; frames by count:"
	grep -E '^(modernc.org/sqlite/lib|database/sql|github.com/3xDevOps/cloudfield/internal/edge)[^ ]*\(' "$f" |
		sed 's/(0x.*//; s/({.*//; s/(\.\.\.)//' | sort | uniq -c | sort -rn | head -25
fi
