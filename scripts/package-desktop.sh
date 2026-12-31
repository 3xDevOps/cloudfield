#!/usr/bin/env bash
set -eo pipefail

tools=$(cd "$(dirname "$0")/.." && pwd)
npm ci --no-audit --no-fund
npm pkg set version="${VERSION#v}" cloudfieldCliVersion="$VERSION"
node node_modules/electron-builder/cli.js --dir --publish never
launch=()
if [[ "$RUNNER_OS" == macOS ]]; then
  cd dist/mac*/Cloudfield.app
  codesign --verify --deep --strict .
  exe=Contents/MacOS/Cloudfield
else
  cd dist/linux*-unpacked
  exe=cloudfield-desktop
  launch=(xvfb-run -a)
fi
zip -qry "$GITHUB_WORKSPACE/$ASSET" .
cd "$GITHUB_WORKSPACE"
export CLOUDFIELD_TEST_DESKTOP_ZIP="$PWD/$ASSET"
go -C "$tools" test ./internal/localops -run '^TestReleaseDesktopZip$' -count=1
cd "$ASSET.app"
if [[ "$RUNNER_OS" == macOS ]]; then
  codesign --verify --deep --strict .
  codesign -dv . 2>&1 | grep 'Signature=adhoc'
  xattr -r . > "$RUNNER_TEMP/attributes"
  ! grep com.apple.quarantine "$RUNNER_TEMP/attributes" || exit 1
fi
export CLOUDFIELD_BIN="$RUNNER_TEMP/cloudfield"
cp "$tools/scripts/desktop-smoke.py" "$CLOUDFIELD_BIN"
chmod +x "$CLOUDFIELD_BIN"
"${launch[@]}" "./$exe" --no-sandbox --user-data-dir="$RUNNER_TEMP/profile" &
pid=$!
trap 'kill "$pid" || true' EXIT
for _ in {1..60}; do
  kill -0 "$pid"
  if test -f "$RUNNER_TEMP/opened"; then exit 0; fi
  sleep 1
done
exit 1
