#!/bin/sh
# Runs the throwaway #1296 spec as root (session containers need it), then
# hands the files back to the session user. $1 is the label for the output.
set -u
. /root/pwlibs/env.sh
cd /workspace/web
sudo -n env "PATH=/root/.bun/bin:$PATH" "HOME=$HOME" \
  "LD_LIBRARY_PATH=$LD_LIBRARY_PATH" "FONTCONFIG_FILE=$FONTCONFIG_FILE" \
  "REPRO_LABEL=${1:-main}" "REPRO_OUT=/tmp/work/repro" \
  bunx playwright test e2e/zz-1296-repro.spec.ts --project=chromium --global-timeout=0 ${2:+-g "$2"}
code=$?
sudo -n chown -R 1000:1000 /tmp/work/repro /workspace/web/test-results 2>/dev/null
sudo -n find /workspace -user root -not -path '*/node_modules/*' -exec chown 1000:1000 {} +
echo "playwright exit: $code"
