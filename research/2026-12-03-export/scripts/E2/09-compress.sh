#!/bin/sh
# Compressed size of the allow-listed configuration set. Nothing is written:
# tar streams into the compressor and only the byte count is kept.
# usage: 09-compress.sh <NUL-separated file list>
list=$1
echo "files: $(tr -cd '\0' < "$list" | wc -c)"
echo "breakdown by second-level directory under the home (files, bytes):"
tr '\0' '\n' < "$list" | while IFS= read -r f; do
  printf '%s\t%s\n' "$(stat -c %s "$f")" "$(echo "$f" | cut -d/ -f3-4)"
done | awk -F'\t' '{n[$2]++; b[$2]+=$1} END {for (k in n) printf "%10d %6d %s\n", b[k], n[k], k}' | sort -rn | head -15
tr '\0' '\n' < "$list" | grep -v '/\.claude/plugins/\|/\.claude/telemetry/' | tr '\n' '\0' > "$list.trim"
for l in "$list" "$list.trim"; do
  echo "== $l: $(tr -cd '\0' < "$l" | wc -c) files"
  echo "tar bytes:    $(tar -cf - --null -T "$l" 2>/dev/null | wc -c)"
  echo "tar.gz -9:    $(tar -cf - --null -T "$l" 2>/dev/null | gzip -9 | wc -c)"
  echo "tar.xz -6:    $(tar -cf - --null -T "$l" 2>/dev/null | xz -6 | wc -c)"
done
command -v zstd >/dev/null || echo "zstd: not installed in this sandbox, tar.zst not measured"
echo "Claude Code memory files, tar.gz -9: $(find /root/.claude/projects -maxdepth 3 -path '*/memory/*.md' -print0 2>/dev/null | tar -cf - --null -T - 2>/dev/null | gzip -9 | wc -c)"
