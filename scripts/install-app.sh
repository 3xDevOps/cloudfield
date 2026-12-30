#!/bin/sh
set -eu

tmp=$(mktemp -d)
trap 'rm -rf "$tmp"' EXIT
echo "Downloading Cloudfield..."
curl -fsSL https://raw.githubusercontent.com/cloudfield-ai/cloudfield/main/scripts/install.sh -o "$tmp/install.sh"
if ! CLOUDFIELD_APP_INSTALL=1 sh "$tmp/install.sh" --client --role client --bin-dir "$HOME/.local/bin" >"$tmp/log" 2>&1; then
	cat "$tmp/log" >&2
	exit 1
fi
sed -n '/^cloudfield install: warning: the desktop app is installed but did not open:/,$ { $!p; d; }
  /^cloudfield install: warning:/p' "$tmp/log" >&2
tail -n 1 "$tmp/log"
