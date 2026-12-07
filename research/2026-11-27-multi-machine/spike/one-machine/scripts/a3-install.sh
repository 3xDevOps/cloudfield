#!/bin/sh
# A3. Runs ON the track A machine as user cf (h.sh -u a3-install.sh), outside
# the Cloudfield server: nothing here touches the server, its data directory
# or a member home. Installs the public releases of Claude Code, Codex and
# OpenCode into one scratch home per agent under ~/a3/, none signed in:
#   claude    the vendor's installer (the one internal/harness names),
#             https://claude.ai/install.sh, run with HOME set to the scratch home
#   codex     the static release binary from github.com/openai/codex releases
#             (the harness installs it through npm; there is no npm here)
#   opencode  the release tarball from github.com/anomalyco/opencode
# Prints each version.
set -eu
A=$HOME/a3
mkdir -p "$A/bin" "$A/dl"
for a in claude codex opencode; do mkdir -p "$A/home-$a"; done

HOME=$A/home-claude sh -c 'curl -fsSL https://claude.ai/install.sh | bash' > "$A/dl/claude-install.log" 2>&1
ln -sf "$A/home-claude/.local/bin/claude" "$A/bin/claude"

mkdir -p "$A/dl/codex"
curl -fsSL -o "$A/dl/codex/codex.tgz" https://github.com/openai/codex/releases/latest/download/codex-x86_64-unknown-linux-musl.tar.gz
tar xzf "$A/dl/codex/codex.tgz" -C "$A/dl/codex"
install -m 0755 "$A/dl/codex/codex-x86_64-unknown-linux-musl" "$A/bin/codex"

mkdir -p "$A/dl/opencode"
curl -fsSL -o "$A/dl/opencode/opencode.tgz" https://github.com/anomalyco/opencode/releases/latest/download/opencode-linux-x64.tar.gz
tar xzf "$A/dl/opencode/opencode.tgz" -C "$A/dl/opencode"
install -m 0755 "$A/dl/opencode/opencode" "$A/bin/opencode"

echo "claude $(HOME=$A/home-claude "$A/bin/claude" --version 2>&1)"
echo "codex $(HOME=$A/home-codex "$A/bin/codex" --version 2>&1)"
echo "opencode $(HOME=$A/home-opencode "$A/bin/opencode" --version 2>&1)"
