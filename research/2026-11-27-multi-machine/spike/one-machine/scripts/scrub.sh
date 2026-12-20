#!/bin/sh
# Runs in the lead's sandbox. Rewrites, in every file under the directory
# given, the test machine's host name to <host>, every IPv4 address except
# 127.0.0.1 and 0.0.0.0 to <address>, SSH key fingerprints to
# SHA256:<fingerprint>, and terminal escape bytes to nothing. Run ids, the
# test member's id and the workspace id are test data and stay.
# Usage: scrub.sh <directory>
set -eu
find "$1" -type f | while read -r f; do
  grep -Iq . "$f" || continue
  perl -pi -e 's/mm-[a-z0-9]+(?:-[a-z0-9]+)*/<host>/g; s/SHA256:[A-Za-z0-9+\/]{43}/SHA256:<fingerprint>/g; s/\b(?!127\.0\.0\.1\b|0\.0\.0\.0\b)(?:\d{1,3}\.){3}\d{1,3}\b/<address>/g; s/\x1b\[[0-9;?]*[a-zA-Z]//g; s/\r//g' "$f"
done
