#!/bin/sh
# Counts, per verifier storm edge log, the lines that show the post-ready
# owner report and directory failing (the logs are too large to keep).
V="$(cd "$(dirname "$0")" && pwd)/out/verify"
for f in /tmp/edgescale-logs/v-storm-*.edge.log; do
	printf '%s directory-not-stored-closing=%s ownership-report-not-recorded=%s enroll-SQLITE_BUSY=%s enroll-deadline=%s\n' \
		"$(basename "$f" .edge.log)" \
		"$(grep -c 'directory not stored; closing' "$f")" \
		"$(grep -c 'ownership report not recorded' "$f")" \
		"$(grep -c 'enroll server: database is locked' "$f")" \
		"$(grep -c 'enroll server: context deadline exceeded' "$f")"
done >"$V/storm-logcounts.txt"
