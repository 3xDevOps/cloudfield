#!/bin/sh
# Global language-tool state: names, counts and where they live. No file contents.
echo "== env that moves installs (names and paths only)"
for v in NPM_CONFIG_PREFIX npm_config_prefix CARGO_INSTALL_ROOT CARGO_HOME RUSTUP_HOME FNM_DIR GOBIN GOPATH UV_TOOL_DIR UV_TOOL_BIN_DIR PIPX_HOME PATH; do
  eval "echo $v=\${$v:-}"
done
echo "== npm ls -g --depth=0 (session user's prefix)"
npm prefix -g 2>&1
npm ls -g --depth=0 2>&1 | sed 's/@[0-9][^ ]*$/@<version>/' | head -60
echo "== npm ls -g with the image's own prefix"
env -u NPM_CONFIG_PREFIX -u npm_config_prefix npm prefix -g 2>&1
env -u NPM_CONFIG_PREFIX -u npm_config_prefix npm ls -g --depth=0 2>&1 | head -20
echo "== pip"
python3 -m pip --version 2>&1 | head -1
python3 -m pip list --user 2>&1 | wc -l
ls /usr/local/lib/python3*/dist-packages 2>/dev/null | wc -l
ls -d "$HOME"/.local/lib/python3*/site-packages 2>/dev/null
ls "$HOME"/.local/lib/python3*/site-packages 2>/dev/null | wc -l
echo "== pipx"
command -v pipx || echo "pipx: not installed"
echo "== cargo install --list"
cargo install --list 2>&1 | grep -c '^[a-z]'
cargo install --list 2>&1 | grep '^[a-z]' | awk '{print $1}' | tr '\n' ' '
echo
ls /usr/local/cargo/bin 2>&1 | tr '\n' ' '
echo
echo "== rustup toolchains"
rustup toolchain list 2>&1
rustup component list --installed 2>&1 | wc -l
rustup target list --installed 2>&1 | tr '\n' ' '
echo
echo "== go"
go env GOBIN GOPATH GOROOT GOTOOLCHAIN 2>&1
ls "$(go env GOPATH)/bin" 2>&1 | tr '\n' ' '
echo
echo "== fnm"
fnm list 2>&1
ls /usr/local/share/fnm/node-versions 2>&1
echo "== uv tools"
uv tool list 2>&1 | head -20
uv tool dir 2>&1
uv python list --only-installed 2>&1 | awk '{print $1}' | head
echo "== bun / deno / pnpm / yarn"
for t in bun deno pnpm yarn; do command -v $t || echo "$t: not on PATH"; done
