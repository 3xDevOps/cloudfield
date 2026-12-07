#!/bin/sh
# Exercises the follow-up half of scripts/install.sh - the role question and
# what each role runs afterwards - with stubbed curl, uname, id, sudo, npm,
# npx and stubbed "binaries" that only log how they were called. Same style
# as deploy-test.sh and publish-release-test.sh.
#
# Checksums are computed with the real sha256 tool rather than stubbed, so
# the download-verify path stays exactly the one users get.
set -eu
# The requests asserted below are the installer's defaults.
unset CLOUDFIELD_REPO AETHER_REPO CLOUDFIELD_BASE_URL AETHER_BASE_URL

script_dir=$(CDPATH= cd -- "$(dirname -- "$0")" && pwd)
tmp=$(mktemp -d)
trap 'rm -rf "$tmp"' EXIT HUP INT TERM

bin="$tmp/bin"           # stubs the installer itself calls
node="$tmp/node"         # npm and npx, dropped from PATH in one case
bindir="$tmp/bindir"     # AETHER_BIN_DIR: where the fake binaries land
sysbin="$tmp/usrlocal"   # stands in for /usr/local/bin
home="$tmp/home"         # HOME, so ~/.local/bin is inside the sandbox
fixtures="$tmp/fixtures" # what the fake curl serves
log="$tmp/cmd.log"
reqs="$tmp/requests.log" # every URL the fake curl was asked for
out="$tmp/out.txt"
err="$tmp/err.txt"
mkdir -p "$bin" "$node" "$bindir" "$sysbin" "$home" "$fixtures"

sha_of() {
	if command -v sha256sum >/dev/null 2>&1; then
		sha256sum "$1" | cut -d' ' -f1
	else
		shasum -a 256 "$1" | cut -d' ' -f1
	fi
}

# --- the release assets the installer downloads --------------------------

# GUI_INTERRUPTS signals the installer the way a terminal delivers Ctrl-C
# during a long build, before the stub logs anything. GUI_FAILS is a build
# that errors.
cat >"$fixtures/aether" <<'EOF'
#!/bin/sh
if [ "${GUI_FAILS:-0}" = 1 ] && [ "${1:-}" = gui ]; then
	echo "aether: gui build: npm ci failed" >&2
	exit 1
fi
if [ "${GUI_INTERRUPTS:-0}" = 1 ] && [ "${1:-}" = gui ]; then
	kill -INT "$PPID"
	exit 130
fi
printf 'aether %s\n' "$*" >>"$CMD_LOG"
if [ "${1:-}" = version ]; then
	sed -n 's/^# release \([^ ]*\) .*/\1/p' "$0"
	exit 0
fi
# The last lines the real build prints, which name the launcher.
if [ "${STUB_OS:-Linux}" = Darwin ]; then
	echo "installed $HOME/Applications/Cloudfield.app"
	echo "open it from Spotlight as Cloudfield"
else
	echo "installed $HOME/.local/share/cloudfield/desktop"
	echo "launcher $HOME/.local/share/applications/aether-desktop.desktop"
	echo "open it from your application menu as Cloudfield"
fi
EOF

# Stands in for the real binary. A completed setup writes the systemd unit,
# which is what the installer checks afterwards, and ends on its next steps.
# It usually writes within the installer's marker's file time, which counts
# as written. SETUP_FAILS is a setup that errors;
# SETUP_DECLINES is the operator answering no to the summary, which the real
# command reports by exiting 0 having written nothing.
cat >"$fixtures/aether-server" <<'EOF'
#!/bin/sh
printf 'aether-server %s\n' "$*" >>"$CMD_LOG"
[ "${SETUP_FAILS:-0}" = 0 ] || exit 1
if [ "${SETUP_DECLINES:-0}" = 1 ]; then
	echo "nothing written"
	exit 0
fi
touch "$AETHER_UNIT_PATH"
echo "next:"
echo "  1. start the server on this machine:"
echo "       sudo systemctl daemon-reload && sudo systemctl enable --now aether-server"
EOF

# $fixtures/releases/<tag>/ holds what each tag publishes, $fixtures/latest
# names the tag github.com/.../releases/latest redirects to, and
# $fixtures/api.json (with api.status and api.headers) is the releases API
# answer. Every manifest is signed with a key made here; the installer under
# test is a copy of install.sh that trusts that key instead of the real one.

openssl genpkey -algorithm ed25519 -out "$tmp/test-key.pem" 2>/dev/null ||
	{ echo "install-test: needs OpenSSL 3 to sign fixture releases (macOS ships LibreSSL: brew install openssl@3 and put its bin first on PATH)" >&2; exit 1; }
test_pub="$(openssl pkey -in "$tmp/test-key.pem" -pubout -outform DER | tail -c 32 | openssl base64 -A)"
openssl genpkey -algorithm ed25519 -out "$tmp/nightly-key.pem" 2>/dev/null
nightly_pub="$(openssl pkey -in "$tmp/nightly-key.pem" -pubout -outform DER | tail -c 32 | openssl base64 -A)"
script="$tmp/install.sh"
sed -e "s|^RELEASE_KEYS=.*|RELEASE_KEYS=\"$test_pub\"|" -e "s|^NIGHTLY_KEYS=.*|NIGHTLY_KEYS=\"$nightly_pub\"|" \
	"$script_dir/install.sh" >"$script"
grep -q "^RELEASE_KEYS=\"$test_pub\"\$" "$script" || { echo "install-test: could not swap the release key" >&2; exit 1; }
grep -q "^NIGHTLY_KEYS=\"$nightly_pub\"\$" "$script" || { echo "install-test: could not swap the nightly key" >&2; exit 1; }

platforms="linux-amd64 linux-arm64 darwin-amd64 darwin-arm64"

# make_release TAG [PREFIX...] writes a complete release: every binary under
# each PREFIX (aether, a release from before the rename, by default), each
# stamped with its tag and its file name so the installed bytes say which
# release and file they came from, checksums.txt, and a manifest in
# json.MarshalIndent form signed with the test key. A release with
# cloudfield-* binaries also carries cloudfield-release.json, the byte copy
# of the signed pair.
make_release() {
	rel="$fixtures/releases/$1"
	tag="$1"
	shift
	rm -rf "$rel"
	mkdir -p "$rel"
	for prefix in "${@:-aether}"; do
		for platform in $platforms; do
			{ cat "$fixtures/aether"; echo "# release $tag $platform"; echo "# file $prefix-$platform"; } >"$rel/$prefix-$platform"
			case "$platform" in linux-*)
				{ cat "$fixtures/aether-server"; echo "# release $tag $platform"; echo "# file $prefix-server-$platform"; } >"$rel/$prefix-server-$platform"
				;;
			esac
		done
	done
	(cd "$rel" && for f in *-*; do printf '%s  %s\n' "$(sha_of "$f")" "$f"; done) >"$rel/checksums.txt"
	{
		printf '{\n  "schema": 1,\n  "version": "%s",\n  "commit": "abc1234",\n' "$tag"
		printf '  "published_at": "2026-10-17T00:00:00Z",\n  "notes_url": "https://example.invalid/notes",\n'
		printf '  "store_schema": 40,\n  "assets": {\n'
		first=yes
		for f in "$rel"/*-*; do
			[ "$first" = yes ] || printf ',\n'
			first=no
			printf '    "%s": {\n      "sha256": "%s",\n      "size": %s\n    }' \
				"${f##*/}" "$(sha_of "$f")" "$(wc -c <"$f" | tr -d ' ')"
		done
		printf '\n  }\n}\n'
	} >"$rel/aether-release.json"
	case " $* " in *" cloudfield "*) : >"$rel/cloudfield-release.json" ;; esac
	sign_release "$tag" "$tmp/test-key.pem"
}

sign_release() {
	rel="$fixtures/releases/$1"
	openssl pkeyutl -sign -inkey "$2" -rawin -in "$rel/aether-release.json" |
		openssl base64 -A >"$rel/aether-release.json.sig"
	echo >>"$rel/aether-release.json.sig"
	if [ -e "$rel/cloudfield-release.json" ]; then
		cp "$rel/aether-release.json" "$rel/cloudfield-release.json"
		cp "$rel/aether-release.json.sig" "$rel/cloudfield-release.json.sig"
	fi
}

# channel_release TAG CHANNEL KEY [AWK] writes a complete release whose
# manifest signs CHANNEL and build 7, rewritten by the awk program AWK when
# given, and signs it with KEY.
channel_release() {
	make_release "$1"
	awk -v c="$2" '{ print } /^  "schema": 1,$/ { printf "  \"channel\": \"%s\",\n  \"build\": 7,\n", c }' \
		"$fixtures/releases/$1/aether-release.json" | awk "${4:-1}" >"$tmp/manifest"
	mv "$tmp/manifest" "$fixtures/releases/$1/aether-release.json"
	sign_release "$1" "$3"
}

# api TAG:FLAGS ... writes the releases API answer, in that order, listing
# each tag's published files. FLAGS is any of d (draft) and p (prerelease).
# Release notes carry quotes, braces, escapes and decoy keys, and every asset
# has an uploader object, so a parser that matches lines instead of reading
# JSON picks the wrong fields.
api() {
	{
		printf '[\n'
		sep=""
		for spec in "$@"; do
			tag="${spec%%:*}" flags="${spec#*:}"
			draft=false pre=false
			case "$flags" in *d*) draft=true ;; esac
			case "$flags" in *p*) pre=true ;; esac
			printf '%s  {\n    "url": "https://api.github.com/x",\n    "author": {"login": "bot", "name": "aether-linux-amd64"},\n' "$sep"
			printf '    "tag_name": "%s",\n    "name": "Release %s",\n    "draft": %s,\n    "prerelease": %s,\n' "$tag" "$tag" "$draft" "$pre"
			printf '    "assets": ['
			asep=""
			if [ -d "$fixtures/releases/$tag" ]; then
				for f in "$fixtures/releases/$tag"/*; do
					[ -e "$f" ] || continue
					printf '%s\n      {"id": 1, "name": "%s", "uploader": {"login": "bot", "name": "x"}, "size": 3}' "$asep" "${f##*/}"
					asep=","
				done
			fi
			printf '\n    ],\n    "body": "fixes \\"tag_name\\": \\"v9.9.9\\", {\\"draft\\": false} [x] \\\\ \\\\\\"end"\n  }'
			sep=",
"
		done
		printf '\n]\n'
	} >"$fixtures/api.json"
	echo 200 >"$fixtures/api.status"
	: >"$fixtures/api.headers"
}

set_latest() { echo "$1" >"$fixtures/latest"; }

mkdir -p "$fixtures/releases"
make_release v0.0.0-test
set_latest v0.0.0-test
api v0.0.0-test:

# --- stubs ---------------------------------------------------------------

# Logs every URL it is asked for, refuses anything without --proto =https,
# and answers like curl: --fail turns a 404 into exit 22 with no file, -w
# prints the status or the final URL. STUB_OFFLINE fakes an unreachable
# GitHub, STUB_OFFLINE_API one that only drops the API, STUB_CUT a download
# cut off mid-transfer (exit 18), STUB_SHORT one that ends early without an
# error, STUB_404_ONCE an asset the CDN serves on the second try, and
# STUB_GONE (tag/file) one that the API lists but never serves, and
# STUB_NO_SIG a mirror that serves no signature at all. STUB_MIRROR is a
# mirror that copied checksums.txt, aether-release.json and the aether-*
# files, and answers every other file with that HTTP status.
cat >"$bin/curl" <<'EOF'
#!/bin/sh
set -eu
url="" out="" fmt="" headers="" fail=no https=no
while [ $# -gt 0 ]; do
	case "$1" in
	-o) out="$2" && shift 2 ;;
	-w) fmt="$2" && shift 2 ;;
	-D) headers="$2" && shift 2 ;;
	--proto) [ "$2" != "=https" ] || https=yes; shift 2 ;;
	-H | --proto-redir | --connect-timeout | --retry) shift 2 ;;
	--fail) fail=yes && shift ;;
	http*) url="$1" && shift ;;
	*) shift ;;
	esac
done
printf '%s\n' "$url" >>"$REQ_LOG"
[ "$https" = yes ] || { echo "curl stub: called without --proto =https" >&2; exit 1; }
offline="${STUB_OFFLINE:-}"
case "$url" in https://api.github.com/*) offline="${offline}${STUB_OFFLINE_API:-}" ;; esac
if [ -n "$offline" ]; then
	host="${url#https://}"
	echo "curl: (6) Could not resolve host: ${host%%/*}" >&2
	exit 6
fi
case "$url" in
https://github.com/*/releases/latest)
	printf '%s' "https://github.com/3xDevOps/cloudfield/releases/tag/$(cat "$FIXTURES/latest")"
	exit 0
	;;
https://api.github.com/repos/*/releases*)
	[ -z "$headers" ] || cp "$FIXTURES/api.headers" "$headers"
	cp "$FIXTURES/api.json" "$out"
	cat "$FIXTURES/api.status" | tr -d '\n'
	exit 0
	;;
https://github.com/*/releases/download/*)
	rest="${url#*/releases/download/}"
	tag="${rest%%/*}" file="${rest#*/}"
	src="$FIXTURES/releases/$tag/$file"
	[ "${STUB_GONE:-}" != "$tag/$file" ] || src=""
	case "$file" in *.sig) [ -z "${STUB_NO_SIG:-}" ] || src="" ;; esac
	status=404
	case "$file" in
	checksums.txt | aether-*) ;;
	*) [ -z "${STUB_MIRROR:-}" ] || src="" status="$STUB_MIRROR" ;;
	esac
	if [ "${STUB_404_ONCE:-}" = "$file" ] && [ ! -e "$FIXTURES/404-once" ]; then
		: >"$FIXTURES/404-once"
		src=""
	fi
	if [ -n "$src" ] && [ -f "$src" ]; then
		if [ "${STUB_CUT:-}" = "$file" ] || [ "${STUB_SHORT:-}" = "$file" ]; then
			head -c 10 "$src" >"$out"
			if [ "${STUB_CUT:-}" = "$file" ]; then
				echo "curl: (18) transfer closed with outstanding read data remaining" >&2
				exit 18
			fi
		else
			cp "$src" "$out"
		fi
		[ -z "$fmt" ] || printf '200'
		exit 0
	fi
	[ -z "$fmt" ] || printf '%s' "$status"
	[ "$fail" = no ] || { echo "curl: (22) The requested URL returned error: $status" >&2; exit 22; }
	exit 0
	;;
esac
echo "curl stub: unexpected URL $url" >&2
exit 1
EOF

# STUB_MV_FAIL=NAME fails the rename onto NAME, the way a busy or read-only
# destination would.
cat >"$bin/mv" <<'EOF'
#!/bin/sh
for last; do :; done
if [ -n "${STUB_MV_FAIL:-}" ] && [ "${last##*/}" = "$STUB_MV_FAIL" ]; then
	echo "mv: cannot move to '$last': Text file busy" >&2
	exit 1
fi
exec /bin/mv "$@"
EOF

# STUB_LN_FAIL is a filesystem that refuses symlinks.
cat >"$bin/ln" <<'EOF'
#!/bin/sh
if [ -n "${STUB_LN_FAIL:-}" ]; then
	for last; do :; done
	echo "ln: failed to create symbolic link '$last': Operation not permitted" >&2
	exit 1
fi
exec /bin/ln "$@"
EOF

cat >"$bin/sleep" <<'EOF'
#!/bin/sh
printf 'sleep %s\n' "$*" >>"$CMD_LOG"
EOF

# A fixed platform keeps the asset names the same on every developer machine.
# STUB_OS fakes a Mac, which is the only place the role default differs, and
# STUB_ARCH another CPU.
cat >"$bin/uname" <<'EOF'
#!/bin/sh
case "${1:-}" in
-m) echo "${STUB_ARCH:-x86_64}" ;;
*) echo "${STUB_OS:-Linux}" ;;
esac
EOF

# Not root unless STUB_UID says so, so the server path goes through sudo.
cat >"$bin/id" <<'EOF'
#!/bin/sh
echo "${STUB_UID:-1000}"
EOF

# Logs, then runs the command as a real root would. STUB_ROOT_DIR names the
# read-only stand-in for /usr/local/bin, whose permissions root would ignore;
# chown is only logged, because no test runs as a user who could do it.
# STUB_SUDO_FAILS is a sudo that cannot ask for a password.
cat >"$bin/sudo" <<'EOF'
#!/bin/sh
printf 'sudo %s\n' "$*" >>"$CMD_LOG"
if [ "${STUB_SUDO_FAILS:-0}" = 1 ]; then
	echo "sudo: a terminal is required to read the password; either use the -S option to read from standard input or configure an askpass helper" >&2
	exit 1
fi
case "${1:-}" in chown) exit 0 ;; esac
if [ -n "${STUB_ROOT_DIR:-}" ]; then
	chmod u+w "$STUB_ROOT_DIR"
	status=0
	"$@" || status=$?
	chmod a-w "$STUB_ROOT_DIR"
	exit "$status"
fi
exec "$@"
EOF

# Every program the installer opens the app with only logs, so no case
# starts a real app. STUB_OPEN_FAILS is one that refuses; STUB_MANAGER is
# the macOS login session launchctl reports.
gio_dir="$tmp/gio" gtk_dir="$tmp/gtk-launch"
mkdir -p "$gio_dir" "$gtk_dir"
for tool in "$gio_dir/gio" "$gtk_dir/gtk-launch" "$bin/open"; do
	cat >"$tool" <<'EOF'
#!/bin/sh
printf '%s %s\n' "${0##*/}" "$*" >>"$CMD_LOG"
[ "${0##*/}" != gtk-launch ] || printf 'gtk-launch data %s\n' "${XDG_DATA_HOME:-}" >>"$CMD_LOG"
{ true <&3; } 2>/dev/null && echo "launcher inherited fd 3" >>"$CMD_LOG"
{ true >&4; } 2>/dev/null && echo "launcher inherited fd 4" >>"$CMD_LOG"
if [ -n "${STUB_OPEN_FAILS:-}" ]; then
	printf '%s: cannot open \\the app\n' "${0##*/}" >&2
	exit 2
fi
EOF
	chmod 0755 "$tool"
done
cat >"$bin/launchctl" <<'EOF'
#!/bin/sh
echo "${STUB_MANAGER:-Aqua}"
EOF
# STUB_MKFIFO_FAILS makes mkfifo fail as it does on a filesystem without FIFOs.
cat >"$bin/mkfifo" <<'EOF'
#!/bin/sh
if [ -n "${STUB_MKFIFO_FAILS:-}" ]; then
	echo "mkfifo: cannot create fifo '$1': Operation not supported" >&2
	exit 1
fi
exec /usr/bin/env -i PATH=/usr/bin:/bin mkfifo "$@"
EOF
chmod 0755 "$bin/mkfifo"

for tool in npm npx; do
	cat >"$node/$tool" <<EOF
#!/bin/sh
printf '$tool %s\n' "\$*" >>"\$CMD_LOG"
EOF
done

chmod 0755 "$bin"/* "$node"/* "$fixtures/aether" "$fixtures/aether-server"

# A PATH with no npm and no npx anywhere on it, for the case that proves the
# client role builds the app on a machine without Node. Dropping the
# directories that carry npm would also drop sh, awk and mktemp, so those
# directories are mirrored into a shadow of symlinks with npm and npx left
# out. gio and gtk-launch are left out the same way, for the cases that
# open the app without them.
shadow="$tmp/no-node"
mkdir -p "$shadow"
no_node_path=""
oldifs="$IFS"
IFS=:
for d in $PATH; do
	[ -d "$d" ] || continue
	if [ ! -x "$d/npm" ] && [ ! -x "$d/npx" ] && [ ! -x "$d/gio" ] && [ ! -x "$d/gtk-launch" ]; then
		no_node_path="${no_node_path:+$no_node_path:}$d"
		continue
	fi
	for f in "$d"/*; do
		base="${f##*/}"
		case "$base" in npm | npx | gio | gtk-launch | '*') continue ;; esac
		[ -e "$shadow/$base" ] || ln -s "$f" "$shadow/$base" 2>/dev/null || true
	done
	case ":${no_node_path}:" in
	*":${shadow}:"*) ;;
	*) no_node_path="${no_node_path:+$no_node_path:}$shadow" ;;
	esac
done
IFS="$oldifs"
no_launcher_path="$bin:$node:$bindir:$no_node_path"
no_node_path="$bin:$bindir:$no_node_path"

export CMD_LOG="$log" FIXTURES="$fixtures" REQ_LOG="$reqs"
# Test seams: a unit path outside /etc, so the post-setup check is real
# without root, and a fake terminal per case (set by answer(), below).
export AETHER_UNIT_PATH="$tmp/aether-server.service"
# The system directory and HOME both point inside the sandbox, so no case can
# write to the real /usr/local/bin or the real ~/.local/bin.
export AETHER_SYSTEM_BIN_DIR="$sysbin" HOME="$home"
export AETHER_VERSION="v0.0.0-test" AETHER_BIN_DIR="$bindir"
export PATH="$bin:$gio_dir:$gtk_dir:$node:$bindir:$PATH"
# No desktop session and no sudo unless a case sets one, so whether the app
# opens never depends on the machine running the tests.
export DISPLAY="" WAYLAND_DISPLAY=""
unset SUDO_USER DOAS_USER PKEXEC_UID CI

# --- harness -------------------------------------------------------------

case_name=""

fail() {
	echo "install-test: ${case_name}: $*" >&2
	echo "--- command log ---" >&2
	cat "$log" >&2 2>/dev/null || true
	echo "--- installer output ---" >&2
	cat "$out" >&2 2>/dev/null || true
	echo "--- installer stderr ---" >&2
	cat "$err" >&2 2>/dev/null || true
	exit 1
}

reset() {
	case_name="$1"
	: >"$log"
	: >"$reqs"
	: >"$out"
	: >"$err"
	rm -f "$bindir/aether" "$bindir/aether-server" "$bindir/cloudfield" "$bindir/cloudfield-server" "$bindir/cfd" "$bindir/cfd-server" \
		"$AETHER_UNIT_PATH"
	chmod 0755 "$sysbin"
	rm -rf "${sysbin:?}"/* "$home/.local"
	rm -f "$answers"
}

# Writes the lines the fake terminal will hand back, one per prompt. No
# arguments means an empty file, which the installer sees as EOF.
answer() {
	: >"$answers"
	for line in "$@"; do printf '%s\n' "$line" >>"$answers"; done
}

answers="$tmp/answers"
# An existing empty file opens as a terminal that answers nothing.
faketty="$tmp/empty-tty"
: >"$faketty"

guard=""
command -v timeout >/dev/null 2>&1 && guard="timeout 120"

ran() { grep -Fq "$1" "$log" || fail "expected to run: $1"; }
not_ran() { ! grep -Fq "$1" "$log" || fail "should not have run: $1"; }
printed() { grep -Fq "$1" "$out" || fail "missing from output: $1"; }
not_printed() { ! grep -Fq "$1" "$out" || fail "should not be in output: $1"; }
# Only the cases that redirect stderr separately can use this; everywhere else
# stderr is folded into $out.
no_stderr() { [ ! -s "$err" ] || fail "wrote to stderr"; }
# Output that is not a terminal carries no color.
plain() { ! grep -q "$(printf '\033')" "$out" || fail "escape codes in output that is not a terminal"; }
activations() { grep -c "systemctl daemon-reload" "$out" || true; }
ends_with() { [ "$(tail -n 1 "$out")" = "$1" ] || fail "last line is not: $1"; }

question="What is this machine?"

# Every run prints the quickstart pointer.
quickstart="https://github.com/3xDevOps/cloudfield/blob/main/docs/quickstart.md"

# --- --role server: aether-server setup runs -----------------------------

# Setup's next steps hold the one activation line, and only the guide
# follows them.
reset "--role server"
AETHER_TTY="$faketty" sh "$script" --role server >"$out" 2>&1 || fail "installer exited non-zero"
ran "aether-server setup"
not_ran "aether gui build"
grep -q "^sudo .*aether-server setup$" "$log" || fail "setup did not go through sudo"
[ "$(activations)" = 1 ] || fail "printed the activation line $(activations) times, want once"
[ "$(sed -n '/systemctl daemon-reload/,$p' "$out")" = "$(printf '%s\n\n%s' \
	"       sudo systemctl daemon-reload && sudo systemctl enable --now aether-server" \
	"Read the quickstart before going further: $quickstart")" ] ||
	fail "more than the guide follows setup's next steps"
plain

# --- a failing setup still lands on the docs, with the rerun command -----

reset "--role server, setup fails"
SETUP_FAILS=1 AETHER_TTY="$faketty" sh "$script" --role server >"$out" 2>&1 || fail "installer exited non-zero"
ran "aether-server setup"
not_ran "aether gui build"
printed "cloudfield install: running cfd-server setup"
printed "This machine is your Cloudfield server"
printed "$quickstart"
printed "  then, on your computer:"
printed "  cloudfield link <this-host>    # on a tailnet: the server's tailnet name"
printed "  cloudfield login               # otherwise, sign in to the edge, Cloudfield's relay"
ends_with "  cloudfield link '<invite link>' # or with an invite link from an admin"
printed "  sudo cfd-server setup          # config, systemd unit, and how to start it"
plain

# --- declining setup exits 0 but writes nothing: no activation line ------

reset "--role server, setup declined"
SETUP_DECLINES=1 AETHER_TTY="$faketty" sh "$script" --role server >"$out" 2>&1 || fail "installer exited non-zero"
ran "aether-server setup"
printed "sudo cfd-server setup"
[ "$(activations)" = 0 ] || fail "offered to activate a service that was never written"
printed "$quickstart"

# --- declining on a box that already has a unit: activating it is right --
#
# The installer's own next steps print it, once, with sudo for a user who
# is not root and without it for root.

reset "--role server, declined but a unit is already installed"
touch -t 200001010000 "$AETHER_UNIT_PATH"
SETUP_DECLINES=1 AETHER_TTY="$faketty" sh "$script" --role server >"$out" 2>&1 || fail "installer exited non-zero"
printed "  sudo systemctl daemon-reload && sudo systemctl enable --now aether-server"
[ "$(activations)" = 1 ] || fail "printed the activation line $(activations) times, want once"
ends_with "  cloudfield link '<invite link>' # or with an invite link from an admin"

reset "--role server as root, declined but a unit is already installed"
touch -t 200001010000 "$AETHER_UNIT_PATH"
SUDO_USER="" STUB_UID=0 SETUP_DECLINES=1 AETHER_TTY="$faketty" sh "$script" --role server >"$out" 2>&1 || fail "installer exited non-zero"
! grep -q "^sudo .*aether-server setup$" "$log" || fail "root ran setup through sudo"
printed "  systemctl daemon-reload && systemctl enable --now aether-server"
not_printed "sudo systemctl"

# Piped to `sudo sh`, the installer is root but the person is not.
reset "--role server through sudo, declined but a unit is already installed"
touch -t 200001010000 "$AETHER_UNIT_PATH"
SUDO_USER=ubuntu STUB_UID=0 SETUP_DECLINES=1 AETHER_TTY="$faketty" sh "$script" --role server >"$out" 2>&1 || fail "installer exited non-zero"
printed "  sudo systemctl daemon-reload && sudo systemctl enable --now aether-server"

reset "--role server, no terminal"
status=0
# shellcheck disable=SC2086
$guard env AETHER_TTY="$tmp/no-such-tty" sh "$script" --role server >"$out" 2>&1 || status=$?
[ "$status" != 0 ] || fail "installer exited 0 without setting up the server"
not_ran "aether-server setup"
[ -x "$bindir/aether-server" ] || fail "the server binary was not installed"
printed "did not set up the server: cfd-server setup asks questions and there is no terminal"
printed "sudo cfd-server install --edge-url https://edge.cloudfield.ai --edge-access <account|approved-devices>"
not_printed "This machine is your Cloudfield server"

# --- --role client: aether gui build runs --------------------------------

reset "--role client"
sh "$script" --role client >"$out" 2>&1 || fail "installer exited non-zero"
ran "aether gui build"
not_ran "aether-server setup"
printed "This machine is a client"
printed "$quickstart"
printed "  open Cloudfield from your applications to link your server, or in a terminal:"
printed "  cfd link <server-host>         # on a tailnet: the server's tailnet name"
ends_with "  cfd link '<invite link>'       # or with an invite link from an admin"
plain

reset "--role client, gui build fails"
GUI_FAILS=1 sh "$script" --role client >"$out" 2>&1 || fail "installer exited non-zero"
ends_with "cloudfield install: the cloudfield CLI is installed in $bindir; the desktop app is not: \`cfd gui build\` exited 1; its error is above"
not_printed "The desktop app was not built"

# --- a client run from a terminal on the desktop opens the app -----------
#
# Through the launcher `gui build` printed, and only for a person at the
# screen running the installer as themselves. Otherwise the closing lines
# are the ones above, with nothing about opening the app.

started="  Cloudfield is starting: link your server in its window, or in a terminal:"
not_opened() {
	not_ran "gio "
	not_ran "gtk-launch "
	not_ran "open "
	not_printed "Cloudfield is starting"
	not_printed "did not open"
}

reset "--role client on a desktop opens the app"
DISPLAY=:0 AETHER_TTY="$faketty" sh "$script" --role client >"$out" 2>&1 || fail "installer exited non-zero"
ran "gio launch $home/.local/share/applications/aether-desktop.desktop"
not_ran "launcher inherited fd"
printed "$started"
not_printed "open Cloudfield from your applications"
printed "  cfd link <server-host>         # on a tailnet: the server's tailnet name"
ends_with "  cfd link '<invite link>'       # or with an invite link from an admin"

reset "--role client on Wayland opens the app"
WAYLAND_DISPLAY=wayland-0 AETHER_TTY="$faketty" sh "$script" --role client >"$out" 2>&1 || fail "installer exited non-zero"
ran "gio launch $home/.local/share/applications/aether-desktop.desktop"

reset "--role client without gio opens the app with gtk-launch"
PATH="$gtk_dir:$no_launcher_path" DISPLAY=:0 AETHER_TTY="$faketty" sh "$script" --role client >"$out" 2>&1 || fail "installer exited non-zero"
ran "gtk-launch aether-desktop"
grep -Fxq "gtk-launch data $home/.local/share" "$log" || fail "gtk-launch did not get the data directory gui build wrote to"
printed "$started"

reset "--role client on a Mac desktop opens the app"
STUB_OS=Darwin AETHER_TTY="$faketty" sh "$script" --role client >"$out" 2>&1 || fail "installer exited non-zero"
ran "open $home/Applications/Cloudfield.app"
printed "$started"

reset "--role client with no display does not open the app"
AETHER_TTY="$faketty" sh "$script" --role client >"$out" 2>&1 || fail "installer exited non-zero"
not_opened
printed "  open Cloudfield from your applications to link your server, or in a terminal:"

reset "--role client over SSH to a Mac does not open the app"
STUB_OS=Darwin STUB_MANAGER=Background AETHER_TTY="$faketty" sh "$script" --role client >"$out" 2>&1 || fail "installer exited non-zero"
not_opened
printed "  open Cloudfield from your applications to link your server, or in a terminal:"

reset "--role client with no terminal does not open the app"
DISPLAY=:0 AETHER_TTY="$tmp/no-such-tty" sh "$script" --role client >"$out" 2>&1 || fail "installer exited non-zero"
not_opened

reset "--role client as root does not open the app"
STUB_UID=0 DISPLAY=:0 AETHER_TTY="$faketty" sh "$script" --role client >"$out" 2>&1 || fail "installer exited non-zero"
not_opened

reset "--role client through sudo does not open the app"
SUDO_USER=tester DISPLAY=:0 AETHER_TTY="$faketty" sh "$script" --role client >"$out" 2>&1 || fail "installer exited non-zero"
not_opened

reset "--role client through doas does not open the app"
DOAS_USER=tester DISPLAY=:0 AETHER_TTY="$faketty" sh "$script" --role client >"$out" 2>&1 || fail "installer exited non-zero"
not_opened

reset "--role client through pkexec does not open the app"
PKEXEC_UID=1000 DISPLAY=:0 AETHER_TTY="$faketty" sh "$script" --role client >"$out" 2>&1 || fail "installer exited non-zero"
not_opened

reset "--role client in CI with a terminal and a display does not open the app"
CI=true DISPLAY=:0 AETHER_TTY="$faketty" sh "$script" --role client >"$out" 2>&1 || fail "installer exited non-zero"
not_opened

reset "--role client without FIFOs still builds and does not open the app"
STUB_MKFIFO_FAILS=1 DISPLAY=:0 AETHER_TTY="$faketty" sh "$script" --role client >"$out" 2>&1 || fail "installer exited non-zero"
ran "aether gui build"
printed "launcher $home/.local/share/applications/aether-desktop.desktop"
not_ran "gio "
not_printed "Cloudfield is starting"
printed "  open Cloudfield from your applications to link your server, or in a terminal:"
tail -n 1 "$out" | grep -q "^cloudfield install: the desktop app is installed but did not open: \`cfd gui build\` ran without its output being read: mkfifo: cannot create fifo '.*/gui-build.fifo': Operation not supported$" ||
	fail "the last line is not mkfifo's error"

# The checks for someone to see the app come first, so a run nobody watches
# says nothing about the FIFO either.
reset "--role client without FIFOs or a display says nothing about opening"
STUB_MKFIFO_FAILS=1 AETHER_TTY="$faketty" sh "$script" --role client >"$out" 2>&1 || fail "installer exited non-zero"
ran "aether gui build"
not_opened

reset "--role client whose build fails does not open the app"
GUI_FAILS=1 DISPLAY=:0 AETHER_TTY="$faketty" sh "$script" --role client >"$out" 2>&1 || fail "installer exited non-zero"
not_opened
ends_with "cloudfield install: the cloudfield CLI is installed in $bindir; the desktop app is not: \`cfd gui build\` exited 1; its error is above"

reset "--role server on a desktop does not open the app"
DISPLAY=:0 AETHER_TTY="$faketty" sh "$script" --role server >"$out" 2>&1 || fail "installer exited non-zero"
not_opened

reset "--role none on a desktop does not open the app"
DISPLAY=:0 AETHER_TTY="$faketty" sh "$script" --role none >"$out" 2>&1 || fail "installer exited non-zero"
not_opened

# A launch that fails is reported with its own error and fails nothing.
reset "--role client whose app does not open"
STUB_OPEN_FAILS=1 DISPLAY=:0 AETHER_TTY="$faketty" sh "$script" --role client >"$out" 2>&1 || fail "installer exited non-zero"
ran "gio launch $home/.local/share/applications/aether-desktop.desktop"
printed "  open Cloudfield from your applications to link your server, or in a terminal:"
not_printed "Cloudfield is starting"
ends_with "cloudfield install: the desktop app is installed but did not open: \`gio launch $home/.local/share/applications/aether-desktop.desktop\` exited 2: gio: cannot open \\the app"

reset "--role client with neither gio nor gtk-launch"
PATH="$no_launcher_path" DISPLAY=:0 AETHER_TTY="$faketty" sh "$script" --role client >"$out" 2>&1 || fail "installer exited non-zero"
printed "  open Cloudfield from your applications to link your server, or in a terminal:"
ends_with "cloudfield install: the desktop app is installed but did not open: neither gio nor gtk-launch is installed"

# --- --role none: binaries only ------------------------------------------

reset "--role none"
sh "$script" --role none >"$out" 2>&1 || fail "installer exited non-zero"
not_ran "aether gui build"
not_ran "aether-server setup"
printed "Nothing else was set up on this machine"
printed "$quickstart"
printed "  cloudfield link <server>       # on a tailnet: the server's tailnet name"
ends_with "  cloudfield link '<invite link>' # or with an invite link from an admin"
plain

reset "--role none, unit already installed"
touch "$AETHER_UNIT_PATH"
sh "$script" --role none >"$out" 2>&1 || fail "installer exited non-zero"
printed "sudo cfd-server update --version v0.0.0-test"
not_printed "sudo cfd-server setup"
not_printed "sudo aether-server setup"

# --- the cloudfield names: relative links beside the real files ----------
#
# The same links the updater makes (internal/selfupdate.Link): a rerun, or
# an install over the links a v0.8.7 updater made, leaves the same state.

links_are() {
	for pair in aether:cloudfield aether-server:cloudfield-server aether:cfd aether-server:cfd-server; do
		[ -L "$bindir/${pair#*:}" ] || fail "$bindir/${pair#*:} is not a link"
		[ "$(readlink "$bindir/${pair#*:}")" = "${pair%%:*}" ] ||
			fail "$bindir/${pair#*:} links to $(readlink "$bindir/${pair#*:}"), want ${pair%%:*}"
	done
	grep -Fq "# release v0.0.0-test" "$bindir/cloudfield" || fail "cloudfield does not run the installed aether"
	grep -Fq "# release v0.0.0-test" "$bindir/cfd" || fail "cfd does not run the installed aether"
	grep -Fq "# release v0.0.0-test" "$bindir/cfd-server" || fail "cfd-server does not run the installed aether-server"
}

reset "a fresh install links the new names, and a rerun keeps them"
sh "$script" --role none >"$out" 2>&1 || fail "installer exited non-zero"
links_are
not_ran "aether version"
not_printed "warning"
not_printed "not Cloudfield's"
ls -li "$bindir/cfd" "$bindir/cfd-server" "$bindir/cloudfield" "$bindir/cloudfield-server" >"$tmp/layout"
sh "$script" --role none >"$out" 2>&1 || fail "rerunning the installer failed"
links_are
not_printed "warning"
not_printed "not Cloudfield's"
ls -li "$bindir/cfd" "$bindir/cfd-server" "$bindir/cloudfield" "$bindir/cloudfield-server" | diff "$tmp/layout" - || fail "rerunning the installer changed the links"

reset "an install over an old one without links adds them"
printf 'old cli' >"$bindir/aether"
printf 'old server' >"$bindir/aether-server"
sh "$script" --role none >"$out" 2>&1 || fail "installer exited non-zero"
links_are

reset "an install over the links an updater made keeps them"
printf 'old cli' >"$bindir/aether"
printf 'old server' >"$bindir/aether-server"
ln -s aether "$bindir/cloudfield"
ln -s aether-server "$bindir/cloudfield-server"
ln -s aether "$bindir/cfd"
ln -s aether-server "$bindir/cfd-server"
sh "$script" --role none >"$out" 2>&1 || fail "installer exited non-zero"
links_are
not_printed "warning"
not_printed "not Cloudfield's"

reset "an absolute link to the binary is kept as it is"
ln -s "$bindir/aether" "$bindir/cloudfield"
sh "$script" --role client >"$out" 2>&1 || fail "installer exited non-zero"
[ "$(readlink "$bindir/cloudfield")" = "$bindir/aether" ] || fail "the absolute link was replaced"
printed "  cfd link <server-host>         # on a tailnet: the server's tailnet name"

# Whatever else holds a new name was not made here: it is left as it is,
# no warning, and the printed commands keep the old names. Only cfd and
# cfd-server, names other programs use, get one line each saying so.
reset "a new name that holds something else is left alone"
printf 'not ours' >"$bindir/cloudfield"
ln -s elsewhere "$bindir/cloudfield-server"
ln -s aether-server "$bindir/cfd"
ln -s aether "$bindir/cfd-server"
sh "$script" --role none >"$out" 2>&1 || fail "installer exited non-zero"
[ "$(cat "$bindir/cloudfield")" = "not ours" ] || fail "the installer replaced $bindir/cloudfield"
[ "$(readlink "$bindir/cloudfield-server")" = elsewhere ] || fail "the installer replaced $bindir/cloudfield-server"
[ "$(readlink "$bindir/cfd")" = aether-server ] || fail "the installer replaced $bindir/cfd"
[ "$(readlink "$bindir/cfd-server")" = aether ] || fail "the installer replaced $bindir/cfd-server"
not_printed "warning"
printed "cloudfield install: $bindir/cfd is not Cloudfield's, so it was left as it is; type aether"
printed "cloudfield install: $bindir/cfd-server is not Cloudfield's, so it was left as it is; type aether-server"
printed "  sudo aether-server setup       # on the server box"
sh "$script" --role client >"$out" 2>&1 || fail "installer exited non-zero"
printed "  aether link <server-host>      # on a tailnet: the server's tailnet name"
GUI_FAILS=1 sh "$script" --role client >"$out" 2>&1 || fail "installer exited non-zero"
ends_with "cloudfield install: the cloudfield CLI is installed in $bindir; the desktop app is not: \`aether gui build\` exited 1; its error is above"
status=0
# shellcheck disable=SC2086
$guard env AETHER_TTY="$tmp/no-such-tty" sh "$script" --role server >"$out" 2>&1 || status=$?
[ "$status" != 0 ] || fail "installer exited 0 without setting up the server"
printed "did not set up the server: aether-server setup asks questions and there is no terminal"
printed "sudo aether-server install --edge-url https://edge.cloudfield.ai --edge-access <account|approved-devices>"

reset "another program at cfd is left alone, said once, and cloudfield is printed"
printf 'not ours' >"$bindir/cfd"
sh "$script" --role client >"$out" 2>&1 || fail "installer exited non-zero"
[ "$(cat "$bindir/cfd")" = "not ours" ] || fail "the installer replaced $bindir/cfd"
[ "$(readlink "$bindir/cloudfield")" = aether ] || fail "cloudfield was not linked"
[ "$(grep -c "not Cloudfield's" "$out")" = 1 ] || fail "the left cfd was not said exactly once"
printed "cloudfield install: $bindir/cfd is not Cloudfield's, so it was left as it is; type cloudfield"
printed "  cloudfield link <server-host>  # on a tailnet: the server's tailnet name"

reset "another program at cfd-server is left alone, said once, and cloudfield-server is printed"
printf 'not ours' >"$bindir/cfd-server"
sh "$script" --role none >"$out" 2>&1 || fail "installer exited non-zero"
[ "$(cat "$bindir/cfd-server")" = "not ours" ] || fail "the installer replaced $bindir/cfd-server"
[ "$(readlink "$bindir/cloudfield-server")" = aether-server ] || fail "cloudfield-server was not linked"
[ "$(grep -c "not Cloudfield's" "$out")" = 1 ] || fail "the left cfd-server was not said exactly once"
printed "cloudfield install: $bindir/cfd-server is not Cloudfield's, so it was left as it is; type cloudfield-server"
printed "  sudo cloudfield-server setup   # on the server box"

reset "a filesystem that refuses symlinks warns and installs"
STUB_LN_FAIL=1 sh "$script" --role client >"$out" 2>&1 || fail "installer exited non-zero"
[ -x "$bindir/aether" ] || fail "the CLI was not installed"
[ ! -e "$bindir/cloudfield" ] && [ ! -L "$bindir/cloudfield" ] || fail "a cloudfield appeared anyway"
printed "cloudfield install: warning: ln: failed to create symbolic link '$bindir/cloudfield': Operation not permitted; aether works as before"
printed "  aether link <server-host>      # on a tailnet: the server's tailnet name"

# --- either layout: every name runs the release just installed ----------
#
# old: aether the file, cloudfield and cfd links to it. swapped: cloudfield
# the file, aether a link to it, cfd a link to aether. An install, rerun,
# upgrade or downgrade keeps the layout it finds and moves every name.

make_release v0.0.1-test

# lay_out LAYOUT TAG puts TAG's CLI in $bindir in LAYOUT.
lay_out() {
	real=aether
	[ "$1" = old ] || real=cloudfield
	cp "$fixtures/releases/$2/aether-linux-amd64" "$bindir/$real"
	chmod 0755 "$bindir/$real"
	if [ "$1" = old ]; then
		ln -s aether "$bindir/cloudfield"
	else
		ln -s cloudfield "$bindir/aether"
	fi
	ln -s aether "$bindir/cfd"
}

# layout_is LAYOUT TAG checks the shape of LAYOUT, one copy of the CLI and
# no staged file left, and that each name prints TAG as its version.
layout_is() {
	real=aether link=cloudfield
	[ "$1" = old ] || { real=cloudfield link=aether; }
	[ -f "$bindir/$real" ] && [ ! -L "$bindir/$real" ] || fail "$bindir/$real is not a file"
	[ "$(ls -l "$bindir/$real" | awk '{print $2}')" = 1 ] || fail "$bindir/$real has a second hard link"
	[ "$(readlink "$bindir/$link")" = "$real" ] || fail "$bindir/$link is not a link to $real"
	[ "$(readlink "$bindir/cfd")" = aether ] || fail "$bindir/cfd is not a link to aether"
	! ls -a "$bindir" | grep -q '\.install\.' || fail "a staged file was left in $bindir"
	for name in aether cloudfield cfd; do
		[ "$("$bindir/$name" version)" = "$2" ] || fail "$name prints $("$bindir/$name" version), want $2"
	done
}

reset "a fresh install makes aether the file"
sh "$script" --role none >"$out" 2>&1 || fail "installer exited non-zero"
layout_is old v0.0.0-test
printed "installed $bindir/aether v0.0.0-test"

for layout in old swapped; do
	for move in reinstall:v0.0.0-test:v0.0.0-test upgrade:v0.0.0-test:v0.0.1-test downgrade:v0.0.1-test:v0.0.0-test; do
		from="${move#*:}"
		from="${from%%:*}"
		to="${move##*:}"
		reset "${move%%:*} over the $layout layout"
		lay_out "$layout" "$from"
		AETHER_VERSION="$to" sh "$script" --role none >"$out" 2>&1 || fail "installer exited non-zero"
		layout_is "$layout" "$to"
	done
done
printed "installed $bindir/cloudfield v0.0.0-test"

reset "a stale /usr/local/bin in the swapped layout names its file"
lay_out swapped v0.0.0-test
mv "$bindir/aether" "$bindir/cloudfield" "$bindir/cfd" "$sysbin/"
(
	unset AETHER_BIN_DIR
	sh "$script" --role client
) >"$out" 2>&1 || fail "installer exited non-zero"
printed "sudo rm -f $sysbin/aether $sysbin/cloudfield $sysbin/cfd"

reset "another spelling of /usr/local/bin is not a stale install of itself"
lay_out swapped v0.0.0-test
mv "$bindir/aether" "$bindir/cloudfield" "$bindir/cfd" "$sysbin/"
sh "$script" --role client --bin-dir "$sysbin/." >"$out" 2>&1 || fail "installer exited non-zero"
not_printed "would shadow"
[ -f "$sysbin/cloudfield" ] && [ ! -L "$sysbin/cloudfield" ] || fail "$sysbin/cloudfield is not a file"

reset "macOS: the swapped layout prints cloudfield"
lay_out swapped v0.0.0-test
STUB_OS=Darwin sh "$script" --role client >"$out" 2>&1 || fail "installer exited non-zero"
printed "  cloudfield link <server-host>  # on a tailnet: the server's tailnet name"
[ -f "$bindir/cloudfield" ] && [ ! -L "$bindir/cloudfield" ] || fail "$bindir/cloudfield is not a file"

# On macOS a release before cfd, started as cfd, saves .../cfd for
# programs to run, so the installer neither makes cfd nor runs the binary
# nor names cfd there; a release that knows cfd makes it when it starts.
reset "macOS: the installer makes no cfd and runs no binary"
STUB_OS=Darwin sh "$script" --role none >"$out" 2>&1 || fail "installer exited non-zero"
not_ran "aether version"
[ ! -e "$bindir/cfd" ] && [ ! -L "$bindir/cfd" ] || fail "the installer made $bindir/cfd"
[ "$(readlink "$bindir/cloudfield")" = aether ] || fail "cloudfield was not linked"

reset "macOS: a root-owned directory gets no binary run as root"
chmod 0555 "$sysbin"
(
	unset AETHER_BIN_DIR
	STUB_OS=Darwin STUB_ROOT_DIR="$sysbin" sh "$script" --role none
) >"$out" 2>&1 || fail "installer exited non-zero"
ran "sudo ln -sn aether $sysbin/cloudfield"
not_ran "aether version"
[ ! -e "$sysbin/cfd" ] && [ ! -L "$sysbin/cfd" ] || fail "the installer made $sysbin/cfd"

reset "macOS: a release before cfd installed over a cfd link prints cloudfield"
ln -s aether "$bindir/cfd"
STUB_OS=Darwin sh "$script" --role client >"$out" 2>&1 || fail "installer exited non-zero"
printed "  cloudfield link <server-host>  # on a tailnet: the server's tailnet name"
not_printed "cfd link"

reset "macOS leaves another program's cfd alone and does not name it"
printf 'not ours' >"$bindir/cfd"
STUB_OS=Darwin sh "$script" --role client >"$out" 2>&1 || fail "installer exited non-zero"
[ "$(cat "$bindir/cfd")" = "not ours" ] || fail "the installer replaced $bindir/cfd"
not_printed "not Cloudfield's"
printed "  cloudfield link <server-host>  # on a tailnet: the server's tailnet name"

# --- AETHER_ROLE=client is the same as --role client ---------------------

reset "AETHER_ROLE=client"
AETHER_ROLE=client sh "$script" >"$out" 2>&1 || fail "installer exited non-zero"
ran "aether gui build"
not_ran "aether-server setup"

# --- CLOUDFIELD_X wins over AETHER_X; an empty one falls back -------------

reset "CLOUDFIELD_ROLE=client"
CLOUDFIELD_ROLE=client sh "$script" >"$out" 2>&1 || fail "installer exited non-zero"
ran "aether gui build"
not_ran "aether-server setup"

reset "CLOUDFIELD_ROLE=client over AETHER_ROLE=server"
CLOUDFIELD_ROLE=client AETHER_ROLE=server sh "$script" >"$out" 2>&1 || fail "installer exited non-zero"
ran "aether gui build"
not_ran "aether-server setup"

reset "empty CLOUDFIELD_ROLE"
CLOUDFIELD_ROLE= AETHER_ROLE=client sh "$script" >"$out" 2>&1 || fail "installer exited non-zero"
ran "aether gui build"
not_ran "aether-server setup"

reset "CLOUDFIELD_VERSION, CLOUDFIELD_BIN_DIR and CLOUDFIELD_COMPONENTS"
CLOUDFIELD_VERSION=v0.0.0-test AETHER_VERSION=v9.9.9-missing \
	CLOUDFIELD_BIN_DIR="$bindir" AETHER_BIN_DIR="$tmp/not-here" \
	CLOUDFIELD_COMPONENTS=client AETHER_COMPONENTS=server \
	sh "$script" --role none >"$out" 2>&1 || fail "installer exited non-zero"
[ -x "$bindir/aether" ] || fail "CLOUDFIELD_BIN_DIR or CLOUDFIELD_VERSION was not used"
[ ! -e "$bindir/aether-server" ] || fail "CLOUDFIELD_COMPONENTS=client installed the server"
[ ! -e "$tmp/not-here" ] || fail "AETHER_BIN_DIR won over CLOUDFIELD_BIN_DIR"

# --- --client implies the client role ------------------------------------

reset "--client"
sh "$script" --client >"$out" 2>&1 || fail "installer exited non-zero"
ran "aether gui build"
[ ! -e "$bindir/aether-server" ] || fail "--client installed the server binary"

# --- --server implies the server role ------------------------------------

reset "--server"
AETHER_TTY="$faketty" sh "$script" --server >"$out" 2>&1 || fail "installer exited non-zero"
ran "aether-server setup"
not_ran "aether gui build"

# --- a role naming a binary that was never installed ---------------------

reset "--server --role client"
sh "$script" --server --role client >"$out" 2>&1 || fail "installer exited non-zero"
not_ran "aether gui build"
printed "the cloudfield CLI was not installed here"
not_printed "No such file or directory"
printed "$quickstart"

# --- flags and answers are case-insensitive ------------------------------

reset "--role SERVER"
AETHER_TTY="$faketty" sh "$script" --role SERVER >"$out" 2>&1 || fail "installer exited non-zero"
ran "aether-server setup"

# --- the question itself, over a fake terminal ---------------------------
#
# Every case above bypasses the prompt. These drive it: AETHER_TTY is an
# undocumented seam that points the installer's terminal reads at a file of
# canned answers.

reset "prompt: server"
answer server
DISPLAY="" WAYLAND_DISPLAY="" AETHER_TTY="$answers" sh "$script" >"$out" 2>&1 || fail "installer exited non-zero"
printed "$question"
printed "role [server]:"
ran "aether-server setup"
not_ran "aether gui build"

reset "prompt: client"
answer client
AETHER_TTY="$answers" sh "$script" >"$out" 2>&1 || fail "installer exited non-zero"
ran "aether gui build"
not_ran "aether-server setup"

reset "prompt: Enter takes server on linux"
answer ""
DISPLAY="" WAYLAND_DISPLAY="" AETHER_TTY="$answers" sh "$script" >"$out" 2>&1 || fail "installer exited non-zero"
printed "role [server]:"
ran "aether-server setup"

reset "prompt: Enter takes client on a Linux desktop"
answer ""
DISPLAY=:0 AETHER_TTY="$answers" sh "$script" >"$out" 2>&1 || fail "installer exited non-zero"
printed "role [client]:"
ran "aether gui build"
not_ran "aether-server setup"

# The platform default must not answer the question: a Mac gets the client
# binary automatically and is still asked, with client as the default.
reset "prompt: Enter takes client on macOS"
answer ""
STUB_OS=Darwin AETHER_TTY="$answers" sh "$script" >"$out" 2>&1 || fail "installer exited non-zero"
printed "$question"
printed "role [client]:"
ran "aether gui build"
not_ran "aether-server setup"
[ ! -e "$bindir/aether-server" ] || fail "macOS installed the server binary"

# An explicit component choice, unlike the platform default, does answer it.
reset "prompt: AETHER_COMPONENTS=client answers the question"
answer server
AETHER_COMPONENTS=client AETHER_TTY="$answers" sh "$script" >"$out" 2>&1 || fail "installer exited non-zero"
not_printed "$question"
ran "aether gui build"
not_ran "aether-server setup"

reset "prompt: an unrecognised answer reprompts"
answer wat none
AETHER_TTY="$answers" sh "$script" >"$out" 2>&1 || fail "installer exited non-zero"
printed "answer server, client, or none"
not_ran "aether gui build"
not_ran "aether-server setup"
printed "Nothing else was set up on this machine"

reset "prompt: answers are case-insensitive"
answer CLIENT
AETHER_TTY="$answers" sh "$script" >"$out" 2>&1 || fail "installer exited non-zero"
ran "aether gui build"

reset "prompt: a terminal that closes takes the default"
answer
# shellcheck disable=SC2086
$guard env AETHER_TTY="$answers" sh "$script" >"$out" 2>&1 || fail "installer blocked or exited non-zero"
ran "aether-server setup"

# --- Ctrl-C during the follow-up stops the installer ---------------------

reset "interrupted build with inherited ignored SIGINT"
status=0
(
	trap '' INT
	GUI_INTERRUPTS=1 sh "$script" --role client
) >"$out" 2>&1 || status=$?
[ "$status" = 130 ] || fail "expected exit 130 after an interrupt, got $status"
not_printed "This machine is a client"
not_printed "$quickstart"

# --- no terminal at all: ask nothing, run nothing, do not block ----------

reset "unopenable terminal"
# shellcheck disable=SC2086
$guard env AETHER_TTY="$tmp/no-such-tty" sh "$script" >"$out" 2>&1 || fail "installer blocked or exited non-zero"
not_printed "$question"
not_ran "aether gui build"
not_ran "aether-server setup"
printed "Nothing else was set up on this machine"
printed "$quickstart"

# --- the same, with no controlling terminal rather than the seam ---------

reset "detached, no role"
detach=""
if ! (exec 3</dev/tty) 2>/dev/null; then
	detach="env"
elif command -v setsid >/dev/null 2>&1; then
	detach="setsid -w"
fi
if [ -n "$detach" ]; then
	# shellcheck disable=SC2086
	$guard $detach sh "$script" >"$out" 2>&1 || fail "installer blocked or exited non-zero"
	not_ran "aether gui build"
	not_ran "aether-server setup"
	printed "Nothing else was set up on this machine"
	printed "$quickstart"
else
	# The "unopenable terminal" case above covers the same branch, so this is
	# a bonus check rather than the only guard.
	echo "install-test: a terminal is attached and setsid is missing; skipping the detached run" >&2
fi

# --- client with no Node: the CLI supplies its own, so the build runs ----
#
# The stub aether does not really build; this asserts the installer stopped
# gating the build on npm, not that a build succeeded.

reset "client without npm or npx on PATH"
PATH="$no_node_path" sh "$script" --role client >"$out" 2>&1 || fail "installer exited non-zero"
ran "aether gui build"
not_ran "aether-server setup"
printed "This machine is a client"
printed "cfd link <server-host> "
not_printed "Node.js 22+"
printed "$quickstart"

# --- where each role installs --------------------------------------------
#
# These are the only cases that drop AETHER_BIN_DIR, so the resolved role
# picks the directory. Each runs in its own subshell so the unset stays there.

reset "client role installs the CLI alone into ~/.local/bin, without sudo"
(
	unset AETHER_BIN_DIR
	sh "$script" --role client
) >"$out" 2>&1 || fail "installer exited non-zero"
[ -x "$home/.local/bin/aether" ] || fail "the CLI did not land in ~/.local/bin"
not_ran "sudo "
printed "installed $home/.local/bin/aether"
ran "aether gui build"
# Linked, but not on PATH: the steps keep the name PATH already finds.
[ "$(readlink "$home/.local/bin/cloudfield")" = aether ] || fail "~/.local/bin/cloudfield is not a link to aether"
printed "  aether link <server-host>      # on a tailnet: the server's tailnet name"
# An aether-server next to the CLI makes `aether update` treat this machine as
# a server, so a client answer must not download or install one.
[ ! -e "$home/.local/bin/aether-server" ] || fail "a client answer installed the server binary"
not_printed "aether-server-linux-amd64"

reset "an explicit component set still wins over the client role"
(
	unset AETHER_BIN_DIR
	AETHER_COMPONENTS=both sh "$script" --role client
) >"$out" 2>&1 || fail "installer exited non-zero"
[ -x "$home/.local/bin/aether" ] || fail "the CLI did not land in ~/.local/bin"
[ -x "$home/.local/bin/aether-server" ] || fail "AETHER_COMPONENTS=both was overridden"

reset "server role installs into /usr/local/bin with sudo and root ownership"
chmod 0555 "$sysbin"
(
	unset AETHER_BIN_DIR
	STUB_ROOT_DIR="$sysbin" AETHER_TTY="$faketty" sh "$script" --role server
) >"$out" 2>&1 || fail "installer exited non-zero"
[ -x "$sysbin/aether-server" ] || fail "the server did not land in /usr/local/bin"
[ ! -e "$home/.local/bin/aether-server" ] || fail "the server went to ~/.local/bin"
ran "sudo cp"
ran "sudo mv -f $sysbin/.aether-server.install."
printed "installed $sysbin/aether-server"
ran "sudo ln -sn aether-server $sysbin/cloudfield-server"
[ "$(readlink "$sysbin/cloudfield-server")" = aether-server ] || fail "$sysbin/cloudfield-server is not a link to aether-server"

reset "--bin-dir wins over the client role"
sh "$script" --role client --bin-dir "$bindir" >"$out" 2>&1 || fail "installer exited non-zero"
[ -x "$bindir/aether" ] || fail "--bin-dir was ignored"
[ "$(readlink "$bindir/cfd")" = aether ] || fail "--bin-dir got no cfd beside aether"
[ ! -e "$home/.local/bin/aether" ] || fail "--bin-dir still used ~/.local/bin"

reset "--bin-dir wins over the server role"
AETHER_TTY="$faketty" sh "$script" --role server --bin-dir "$bindir" >"$out" 2>&1 || fail "installer exited non-zero"
[ -x "$bindir/aether-server" ] || fail "--bin-dir was ignored"
[ ! -e "$sysbin/aether-server" ] || fail "--bin-dir still used /usr/local/bin"

reset "role none keeps /usr/local/bin"
(
	unset AETHER_BIN_DIR
	sh "$script" --role none
) >"$out" 2>&1 || fail "installer exited non-zero"
[ -x "$sysbin/aether" ] || fail "role none did not use /usr/local/bin"
[ ! -e "$home/.local/bin/aether" ] || fail "role none used ~/.local/bin"
not_printed "would shadow"

# The no-sudo install carries no aether-server, so only a CLI-only install
# may offer it.
reset "role none without a usable sudo says the server needs root"
status=0
(
	unset AETHER_BIN_DIR
	STUB_SUDO_FAILS=1 sh "$script" --role none
) >"$out" 2>&1 || status=$?
[ "$status" != 0 ] || fail "installer exited 0 though sudo failed"
printed "a terminal is required to read the password"
printed "Installing the server needs root, passwordless sudo, or a terminal where sudo can ask for the password: rerun as root, or over \`ssh -t\`"
not_printed "sh -s -- --client"

reset "macOS role none without a usable sudo points at the no-sudo client install"
status=0
(
	unset AETHER_BIN_DIR
	STUB_OS=Darwin STUB_SUDO_FAILS=1 sh "$script" --role none
) >"$out" 2>&1 || status=$?
[ "$status" != 0 ] || fail "installer exited 0 though sudo failed"
printed "sh -s -- --client --role none --bin-dir \"\$HOME/.local/bin\""

# --- the PATH line, one per shell ----------------------------------------
#
# ~/.local/bin is not on the test PATH, so the client role always prints it.

path_case() {
	reset "PATH hint for ${1##*/}"
	(
		unset AETHER_BIN_DIR
		SHELL="$1" STUB_OS="${3:-Linux}" sh "$script" --role client
	) >"$out" 2>"$err" || fail "installer exited non-zero"
	no_stderr
	printed "$home/.local/bin is not on your PATH"
	printed "$2"
	printed "the desktop app looks in ~/.local/bin itself"
}

path_case /usr/bin/fish "fish_add_path $home/.local/bin"
path_case /bin/zsh '>> ~/.zshrc'
path_case /bin/bash '>> ~/.bashrc'
path_case /bin/bash '>> ~/.bash_profile' Darwin
path_case /bin/ksh "add this to your shell profile"

# No SHELL at all: a container, a cron job, a CI runner. `${SHELL##*/}` under
# `set -u` is a fatal "parameter not set" there, which left a blank line where
# the fix should be. A shell that sets SHELL for itself - bash does - takes one
# of the named branches instead, so this is only a real test of the fallback
# under dash or busybox ash; what it asserts holds either way.
reset "no SHELL: still one runnable line, and nothing on stderr"
(
	unset AETHER_BIN_DIR
	unset SHELL
	sh "$script" --role client
) >"$out" 2>"$err" || fail "installer exited non-zero"
no_stderr
printed "$home/.local/bin is not on your PATH"
grep -q "^  .*${home}/.local/bin" "$out" || fail "the PATH hint names no directory"

# The same case under a shell that leaves SHELL alone, which is the one the
# `curl ... | sh` line lands on. dash and busybox ash are the two that ship as
# /bin/sh; either proves the generic fallback branch, and CI has dash.
strict=""
if command -v dash >/dev/null 2>&1; then
	strict="dash"
elif command -v busybox >/dev/null 2>&1; then
	strict="busybox sh"
fi
if [ -n "$strict" ]; then
	reset "no SHELL under $strict: the generic export"
	(
		unset AETHER_BIN_DIR
		unset SHELL
		# shellcheck disable=SC2086
		$strict "$script" --role client
	) >"$out" 2>"$err" || fail "installer exited non-zero"
	no_stderr
	printed "add this to your shell profile"
	grep -q "^  .*${home}/.local/bin" "$out" || fail "the PATH hint names no directory"
else
	echo "install-test: no dash or busybox; skipping the strict-shell no-SHELL case" >&2
fi

reset "no PATH hint when the directory is already on PATH"
(
	unset AETHER_BIN_DIR
	PATH="$home/.local/bin:$PATH" sh "$script" --role client
) >"$out" 2>"$err" || fail "installer exited non-zero"
no_stderr
not_printed "is not on your PATH"
not_printed "the desktop app looks in"

reset "a trailing slash on --bin-dir does not fake a PATH miss"
sh "$script" --role client --bin-dir "$bindir/" >"$out" 2>&1 || fail "installer exited non-zero"
[ -x "$bindir/aether" ] || fail "--bin-dir with a trailing slash installed nothing"
not_printed "is not on your PATH"

# --- an older /usr/local/bin/aether would shadow the new one -------------

reset "stale /usr/local/bin/aether on a client"
: >"$sysbin/aether"
(
	unset AETHER_BIN_DIR
	sh "$script" --role client
) >"$out" 2>&1 || fail "installer exited non-zero"
printed "an older $sysbin/aether would shadow $home/.local/bin/aether"
printed "sudo rm -f $sysbin/aether"
not_printed "$sysbin/cloudfield"

reset "a stale /usr/local/bin/aether and its link"
: >"$sysbin/aether"
ln -s aether "$sysbin/cloudfield"
ln -s aether "$sysbin/cfd"
(
	unset AETHER_BIN_DIR
	sh "$script" --role client
) >"$out" 2>&1 || fail "installer exited non-zero"
printed "sudo rm -f $sysbin/aether $sysbin/cloudfield $sysbin/cfd"

reset "stale /usr/local/bin/aether warns for an explicit --bin-dir too"
: >"$sysbin/aether"
sh "$script" --role client --bin-dir "$bindir" >"$out" 2>&1 || fail "installer exited non-zero"
printed "an older $sysbin/aether would shadow $bindir/aether"

# Without normalising the path the check compares the install directory
# against itself and tells the user to delete what was just written.
reset "a trailing slash on --bin-dir does not warn about its own binary"
: >"$sysbin/aether"
sh "$script" --role client --bin-dir "$sysbin/" >"$out" 2>&1 || fail "installer exited non-zero"
[ -x "$sysbin/aether" ] || fail "--bin-dir with a trailing slash installed nothing"
not_printed "would shadow"

# These drop AETHER_VERSION, so the installer resolves releases/latest and,
# when that tag is incomplete, the releases API. Each starts from an empty
# fake host and an existing install it must either replace or leave alone.

requested() { grep -Fq "$1" "$reqs" || fail "expected a request for $1"; }
not_requested() { ! grep -Fq "$1" "$reqs" || fail "should not have requested $1"; }
installed_from() {
	grep -Fq "# release $1" "$bindir/${3:-aether}" || fail "${3:-aether} is not from $1 $2"
	grep -Fq "$2" "$bindir/${3:-aether}" || fail "${3:-aether} is not the $2 binary"
}
installed_file() {
	grep -Fqx "# file $2" "$bindir/$1" || fail "$1 is not the release's $2"
}
untouched() {
	[ "$(cat "$bindir/aether")" = "old cli" ] || fail "the existing aether was replaced"
	[ "$(cat "$bindir/aether-server")" = "old server" ] || fail "the existing aether-server was replaced"
	no_staged
}
no_staged() {
	for f in "$bindir"/.*.install.*; do
		[ ! -e "$f" ] || fail "a staged binary was left behind: $f"
	done
}

host() {
	reset "$1"
	rm -rf "$fixtures/releases" "$fixtures/404-once"
	mkdir -p "$fixtures/releases"
	printf 'old cli' >"$bindir/aether"
	printf 'old server' >"$bindir/aether-server"
}

latest_install() {
	(
		unset AETHER_VERSION
		sh "$script" --role none "$@"
	) >"$out" 2>&1
}

complete="the newest complete release"

host "latest exists with no assets: the previous complete release installs"
make_release v0.7.0-alpha.11
mkdir -p "$fixtures/releases/v0.7.0-alpha.12"
set_latest v0.7.0-alpha.12
api v0.7.0-alpha.12: v0.7.0-alpha.11:
latest_install || fail "installer exited non-zero"
printed "v0.7.0-alpha.12 is not fully published yet (no checksums.txt); installing v0.7.0-alpha.11, $complete"
installed_from v0.7.0-alpha.11 linux-amd64 aether
installed_from v0.7.0-alpha.11 linux-amd64 aether-server
printed "verified aether-release.json.sig for v0.7.0-alpha.11 against release key $test_pub"
requested "https://api.github.com/repos/3xDevOps/cloudfield/releases?per_page=100"
requested "https://github.com/3xDevOps/cloudfield/releases/latest"
requested "https://github.com/3xDevOps/cloudfield/releases/download/v0.7.0-alpha.11/aether-linux-amd64"
grep "/releases/" "$reqs" | grep -Ev '^https://(api\.)?github\.com/(repos/)?3xDevOps/cloudfield/releases' &&
	fail "requested a release outside 3xDevOps/cloudfield: $(cat "$reqs")"
grep "/releases/download/" "$reqs" | grep -v "/v0.7.0-alpha.12/checksums.txt$" | grep -vq "/v0.7.0-alpha.11/" &&
	fail "downloaded from a second release"
latest_install || fail "rerunning the installer failed"
installed_from v0.7.0-alpha.11 linux-amd64 aether
no_staged

host "the releases API answer as compact JSON"
make_release v0.7.0-alpha.11
mkdir -p "$fixtures/releases/v0.7.0-alpha.12"
set_latest v0.7.0-alpha.12
api v0.7.0-alpha.12: v0.7.0-alpha.11:
tr -d '\n' <"$fixtures/api.json" >"$fixtures/api.compact" && mv "$fixtures/api.compact" "$fixtures/api.json"
latest_install || fail "installer exited non-zero"
installed_from v0.7.0-alpha.11 linux-amd64

host "latest has its signature but no manifest yet: fall back"
make_release v0.7.0-alpha.11
make_release v0.7.0-alpha.12
rm "$fixtures/releases/v0.7.0-alpha.12/aether-release.json"
set_latest v0.7.0-alpha.12
api v0.7.0-alpha.12: v0.7.0-alpha.11:
latest_install || fail "installer exited non-zero"
printed "v0.7.0-alpha.12 is not fully published yet (no aether-release.json); installing v0.7.0-alpha.11, $complete"
installed_from v0.7.0-alpha.11 linux-amd64

host "latest has its manifest but no signature yet: fall back"
make_release v0.7.0-alpha.11
make_release v0.7.0-alpha.12
rm "$fixtures/releases/v0.7.0-alpha.12/aether-release.json.sig"
set_latest v0.7.0-alpha.12
api v0.7.0-alpha.12: v0.7.0-alpha.11:
latest_install || fail "installer exited non-zero"
printed "v0.7.0-alpha.12 is not fully published yet (no aether-release.json.sig); installing v0.7.0-alpha.11, $complete"
installed_from v0.7.0-alpha.11 linux-amd64

host "a complete latest release from before signing installs on checksums.txt"
make_release v0.7.0-alpha.11
rm "$fixtures/releases/v0.7.0-alpha.11/aether-release.json" "$fixtures/releases/v0.7.0-alpha.11/aether-release.json.sig"
set_latest v0.7.0-alpha.11
latest_install || fail "installer exited non-zero"
printed "v0.7.0-alpha.11 has no signed aether-release.json (it predates release signing); verifying SHA-256 against checksums.txt only"
printed "verified aether-linux-amd64, aether-server-linux-amd64 against checksums.txt only"
installed_from v0.7.0-alpha.11 linux-amd64
not_requested "https://api.github.com/"

# A tag at or after the first signed release with neither manifest file is
# mid-publish or has been stripped, not old.
host "a release that must be signed, with both manifest files gone: fall back"
make_release v0.7.0-alpha.11
make_release v0.7.0-alpha.13
rm "$fixtures/releases/v0.7.0-alpha.13/aether-release.json" "$fixtures/releases/v0.7.0-alpha.13/aether-release.json.sig"
make_release v0.7.0-alpha.12
rm "$fixtures/releases/v0.7.0-alpha.12/aether-release.json" "$fixtures/releases/v0.7.0-alpha.12/aether-release.json.sig"
set_latest v0.7.0-alpha.13
api v0.7.0-alpha.13: v0.7.0-alpha.12: v0.7.0-alpha.11:
latest_install || fail "installer exited non-zero"
printed "v0.7.0-alpha.13 is not fully published yet (no aether-release.json); installing v0.7.0-alpha.11, $complete"
not_requested "/v0.7.0-alpha.12/"
installed_from v0.7.0-alpha.11 linux-amd64

host "latest is missing this platform's binary: fall back after the CDN retries"
make_release v0.7.0-alpha.11
make_release v0.7.0-alpha.12
rm "$fixtures/releases/v0.7.0-alpha.12/aether-linux-amd64"
set_latest v0.7.0-alpha.12
api v0.7.0-alpha.12: v0.7.0-alpha.11:
latest_install || fail "installer exited non-zero"
printed "v0.7.0-alpha.12 is not fully published yet (no aether-linux-amd64); installing v0.7.0-alpha.11, $complete"
[ "$(grep -c '^sleep' "$log")" = 3 ] || fail "expected three CDN retries"
installed_from v0.7.0-alpha.11 linux-amd64

host "latest's manifest lists a binary checksums.txt omits: fail, do not fall back"
make_release v0.7.0-alpha.11
make_release v0.7.0-alpha.12
grep -v ' aether-server-linux-amd64$' "$fixtures/releases/v0.7.0-alpha.12/checksums.txt" >"$tmp/sums"
mv "$tmp/sums" "$fixtures/releases/v0.7.0-alpha.12/checksums.txt"
set_latest v0.7.0-alpha.12
api v0.7.0-alpha.12: v0.7.0-alpha.11:
if latest_install; then fail "installed despite the disagreement"; fi
printed "aether-release.json for v0.7.0-alpha.12 lists aether-server-linux-amd64 but checksums.txt does not; not installing it"
not_requested "https://api.github.com/"
untouched

host "a release whose checksums.txt and manifest both omit a binary is incomplete"
make_release v0.7.0-alpha.11
make_release v0.7.0-alpha.12
rm "$fixtures/releases/v0.7.0-alpha.12/aether-server-linux-amd64"
(cd "$fixtures/releases/v0.7.0-alpha.12" && grep -v ' aether-server-linux-amd64$' checksums.txt >sums && mv sums checksums.txt)
awk '/"aether-server-linux-amd64": \{/ { skip = 4 } skip { skip--; next } { print }' \
	"$fixtures/releases/v0.7.0-alpha.12/aether-release.json" >"$tmp/manifest"
mv "$tmp/manifest" "$fixtures/releases/v0.7.0-alpha.12/aether-release.json"
sign_release v0.7.0-alpha.12 "$tmp/test-key.pem"
set_latest v0.7.0-alpha.12
api v0.7.0-alpha.12: v0.7.0-alpha.11:
latest_install || fail "installer exited non-zero"
printed "v0.7.0-alpha.12 is not fully published yet (checksums.txt does not list cloudfield-server-linux-amd64); installing v0.7.0-alpha.11"
installed_from v0.7.0-alpha.11 linux-amd64 aether-server

# A release from the rename on publishes each binary as cloudfield-*, beside
# an aether-* copy for the updaters already installed, and its signed pair
# also as cloudfield-release.json. A new install names only the new files;
# the installed files keep their names.
host "a release with both names installs and names only the cloudfield-* files"
make_release v0.7.0-alpha.12 cloudfield aether
set_latest v0.7.0-alpha.12
latest_install || fail "installer exited non-zero"
printed "downloading cloudfield-linux-amd64 v0.7.0-alpha.12"
printed "downloading cloudfield-server-linux-amd64 v0.7.0-alpha.12"
printed "verified cloudfield-release.json.sig for v0.7.0-alpha.12 against release key $test_pub"
printed "verified cloudfield-linux-amd64, cloudfield-server-linux-amd64 against the signed cloudfield-release.json and checksums.txt"
not_printed "aether-release.json"
not_printed "aether-linux"
not_printed "aether-server-linux"
installed_file aether cloudfield-linux-amd64
installed_file aether-server cloudfield-server-linux-amd64
[ "$(readlink "$bindir/cloudfield")" = aether ] || fail "cloudfield is not a link to aether"
[ "$(readlink "$bindir/cfd-server")" = aether-server ] || fail "cfd-server is not a link to aether-server"
not_requested "/aether-release.json"
not_requested "/aether-linux-amd64"
not_requested "/aether-server-linux-amd64"

host "a release with only cloudfield-* binaries installs"
make_release v0.7.0-alpha.12 cloudfield
set_latest v0.7.0-alpha.12
latest_install || fail "installer exited non-zero"
installed_file aether cloudfield-linux-amd64
installed_file aether-server cloudfield-server-linux-amd64

host "the newest complete release may list only the cloudfield-* binaries"
make_release v0.7.0-alpha.11 cloudfield
mkdir -p "$fixtures/releases/v0.7.0-alpha.12"
set_latest v0.7.0-alpha.12
api v0.7.0-alpha.12: v0.7.0-alpha.11:
latest_install || fail "installer exited non-zero"
printed "v0.7.0-alpha.12 is not fully published yet (no checksums.txt); installing v0.7.0-alpha.11, $complete"
installed_file aether-server cloudfield-server-linux-amd64

# cloudfield-release.json is read only when both of its files answer 200,
# each asked for once; a .sig the CDN does not serve yet falls back to the
# pair every signed release keeps.
host "a release whose cloudfield-release.json.sig is not served reads aether-release.json"
make_release v0.7.0-alpha.12 cloudfield aether
rm "$fixtures/releases/v0.7.0-alpha.12/cloudfield-release.json.sig"
sh "$script" --role none --version v0.7.0-alpha.12 >"$out" 2>&1 || fail "installer exited non-zero"
printed "verified aether-release.json.sig for v0.7.0-alpha.12 against release key $test_pub"
printed "verified cloudfield-linux-amd64, cloudfield-server-linux-amd64 against the signed aether-release.json and checksums.txt"
installed_file aether cloudfield-linux-amd64
not_ran "sleep"

host "a cloudfield-release.json that is not the signed manifest is refused"
make_release v0.7.0-alpha.12 cloudfield aether
sed 's/abc1234/abc1235/' "$fixtures/releases/v0.7.0-alpha.12/aether-release.json" >"$fixtures/releases/v0.7.0-alpha.12/cloudfield-release.json"
set_latest v0.7.0-alpha.12
if latest_install; then fail "installed from an unsigned cloudfield-release.json"; fi
printed "cloudfield-release.json for v0.7.0-alpha.12 is not signed by a trusted release key; not installing it"
untouched

# A mirror (CLOUDFIELD_BASE_URL) may hold a full copy of a release from
# before the rename and answer 403, as an object store that hides its
# listing does, for a file it does not hold: such a release is fetched
# request for request as before.
host "a mirror that answers 403 for files it does not hold serves a release from before the rename"
make_release v0.7.0-alpha.12
STUB_MIRROR=403 sh "$script" --role none --version v0.7.0-alpha.12 >"$out" 2>&1 || fail "installer exited non-zero"
installed_file aether aether-linux-amd64
url="https://github.com/3xDevOps/cloudfield/releases/download/v0.7.0-alpha.12"
printf '%s\n' "$url/checksums.txt" "$url/aether-release.json" "$url/aether-release.json.sig" \
	"$url/aether-linux-amd64" "$url/aether-server-linux-amd64" >"$tmp/want"
diff -u "$tmp/want" "$reqs" || fail "a release from before the rename was not fetched as before"

# A mirror that copied a release with both names but only its aether-*
# files: each cloudfield-* file that answers 403, or 404 after the CDN
# retries, falls back to its aether-* copy, checked against the same
# signed manifest.
for status in 403 404; do
	host "a mirror that answers $status for the cloudfield-* files of a release with both names"
	make_release v0.7.0-alpha.12 cloudfield aether
	STUB_MIRROR=$status sh "$script" --role none --version v0.7.0-alpha.12 >"$out" 2>&1 || fail "installer exited non-zero"
	printed "$url/cloudfield-linux-amd64 answered HTTP $status; downloading aether-linux-amd64 instead"
	printed "verified aether-linux-amd64, aether-server-linux-amd64 against the signed aether-release.json and checksums.txt"
	installed_file aether aether-linux-amd64
	installed_file aether-server aether-server-linux-amd64
	requested "$url/cloudfield-release.json"
	case $status in
	403) not_ran "sleep" ;;
	404) ran "sleep 2" ;;
	esac
done

# Readiness is per install: a client install does not need aether-server.
reset "a client install takes a latest release missing only the server"
printf 'old cli' >"$bindir/aether"
latest_install --client || fail "installer exited non-zero"
installed_from v0.7.0-alpha.12 linux-amd64
not_requested "https://api.github.com/"

host "prereleases and drafts are ignored, newest semver wins"
make_release v0.8.0-rc.1
channel_release v0.8.1-nightly.1 nightly "$tmp/nightly-key.pem"
make_release v0.7.1
make_release v0.7.0-alpha.9
make_release v0.7.0-alpha.10
make_release v0.7.0-alpha.10.5
rm "$fixtures/releases/v0.7.0-alpha.10.5/aether-release.json"
make_release v0.7.0-alpha.11
mkdir -p "$fixtures/releases/v0.9.0"
set_latest v0.9.0
api v0.7.0-alpha.9: v0.8.0-rc.1:p v0.8.1-nightly.1:p v0.7.0-alpha.10.5: v0.9.0: v0.7.1:d v0.7.0-alpha.11: v0.7.0-alpha.10: not-a-version:
STUB_GONE=v0.7.0-alpha.11/aether-server-linux-amd64 latest_install || fail "installer exited non-zero"
printed "skipping v0.7.0-alpha.11: not fully published (no aether-server-linux-amd64)"
not_requested "/v0.7.0-alpha.10.5/"
printed "v0.9.0 is not fully published yet (no checksums.txt); installing v0.7.0-alpha.10, $complete"
installed_from v0.7.0-alpha.10 linux-amd64
not_requested "/v0.8.0-rc.1/"
not_requested "/v0.8.1-nightly.1/"
not_requested "/v0.7.1/"
not_requested "/v0.7.0-alpha.9/"

host "a fallback is never newer than latest"
make_release v0.8.0
make_release v0.7.0-alpha.11
mkdir -p "$fixtures/releases/v0.7.0-alpha.12"
set_latest v0.7.0-alpha.12
api v0.8.0: v0.7.0-alpha.12: v0.7.0-alpha.11:
latest_install || fail "installer exited non-zero"
installed_from v0.7.0-alpha.11 linux-amd64
not_requested "/v0.8.0/"

# A mirror or an asset editor that 404s every signature must not turn the
# fallback into an install of an unsigned release.
host "every signature missing: no fallback to an unsigned release"
make_release v0.7.0-alpha.11
rm "$fixtures/releases/v0.7.0-alpha.11/aether-release.json" "$fixtures/releases/v0.7.0-alpha.11/aether-release.json.sig"
make_release v0.7.0-alpha.12
make_release v0.7.0-alpha.13
set_latest v0.7.0-alpha.13
api v0.7.0-alpha.13: v0.7.0-alpha.12: v0.7.0-alpha.11:
if STUB_NO_SIG=1 latest_install; then fail "installed with every signature missing"; fi
printed "skipping v0.7.0-alpha.12: not fully published (no aether-release.json.sig)"
printed "no complete release for linux/amd64"
not_requested "/v0.7.0-alpha.11/"
untouched

host "no complete release at all"
mkdir -p "$fixtures/releases/v0.7.0-alpha.12"
set_latest v0.7.0-alpha.12
api v0.7.0-alpha.12:
if latest_install; then fail "installed with no complete release"; fi
printed "no complete release for linux/amd64 among the newest 100 releases of 3xDevOps/cloudfield; pass --version <tag>"
untouched

host "checksum mismatch on latest fails without falling back"
make_release v0.7.0-alpha.11
make_release v0.7.0-alpha.12
tr 'a' 'b' <"$fixtures/releases/v0.7.0-alpha.12/aether-linux-amd64" >"$tmp/corrupt"
mv "$tmp/corrupt" "$fixtures/releases/v0.7.0-alpha.12/aether-linux-amd64"
set_latest v0.7.0-alpha.12
api v0.7.0-alpha.12: v0.7.0-alpha.11:
if latest_install; then fail "a corrupt binary installed"; fi
printed "checksum mismatch for aether-linux-amd64 v0.7.0-alpha.12"
not_requested "https://api.github.com/"
not_requested "/v0.7.0-alpha.11/"
untouched

host "a manifest signed by an untrusted key fails without falling back"
make_release v0.7.0-alpha.11
make_release v0.7.0-alpha.12
openssl genpkey -algorithm ed25519 -out "$tmp/other-key.pem" 2>/dev/null
sign_release v0.7.0-alpha.12 "$tmp/other-key.pem"
set_latest v0.7.0-alpha.12
api v0.7.0-alpha.12: v0.7.0-alpha.11:
if latest_install; then fail "an untrusted manifest installed"; fi
printed "aether-release.json for v0.7.0-alpha.12 is not signed by a trusted release key; not installing it"
not_requested "https://api.github.com/"
not_requested "/v0.7.0-alpha.12/aether-linux-amd64"
untouched

host "the shipped installer trusts only the real release key"
make_release v0.7.0-alpha.12
if AETHER_VERSION=v0.7.0-alpha.12 sh "$script_dir/install.sh" --role none >"$out" 2>&1; then
	fail "the real installer accepted a test-signed manifest"
fi
printed "is not signed by a trusted release key"
untouched

host "the shipped installer refuses a nightly signed by another nightly key"
channel_release v0.11.0-nightly.5 nightly "$tmp/nightly-key.pem"
if sh "$script_dir/install.sh" --role none --version v0.11.0-nightly.5 >"$out" 2>&1; then
	fail "the real installer accepted a test-signed nightly"
fi
printed "aether-release.json for v0.11.0-nightly.5 is not signed by a trusted release key; not installing it"
untouched

pinned() { sh "$script" --role none --version "$1" >"$out" 2>&1; }

host "a nightly signed with the nightly key installs"
channel_release v0.11.0-nightly.5 nightly "$tmp/nightly-key.pem"
pinned v0.11.0-nightly.5 || fail "installer exited non-zero"
printed "verified aether-release.json.sig for v0.11.0-nightly.5 against nightly key $nightly_pub"
installed_from v0.11.0-nightly.5 linux-amd64 aether
installed_from v0.11.0-nightly.5 linux-amd64 aether-server

host "CLOUDFIELD_VERSION naming a nightly installs it"
channel_release v0.11.0-nightly.5 nightly "$tmp/nightly-key.pem"
(
	unset AETHER_VERSION
	CLOUDFIELD_VERSION=v0.11.0-nightly.5 sh "$script" --role none
) >"$out" 2>&1 || fail "installer exited non-zero"
printed "verified aether-release.json.sig for v0.11.0-nightly.5 against nightly key $nightly_pub"
installed_from v0.11.0-nightly.5 linux-amd64

host "without a named tag, a nightly-key Latest is refused"
channel_release v0.11.0-nightly.5 nightly "$tmp/nightly-key.pem"
set_latest v0.11.0-nightly.5
if latest_install; then fail "installed a nightly nobody named"; fi
printed "aether-release.json for v0.11.0-nightly.5 is not signed by a trusted release key; not installing it"
not_requested "/v0.11.0-nightly.5/aether-linux-amd64"
untouched

host "a nightly signed with the release key installs"
channel_release v0.11.0-nightly.5 nightly "$tmp/test-key.pem"
pinned v0.11.0-nightly.5 || fail "installer exited non-zero"
printed "verified aether-release.json.sig for v0.11.0-nightly.5 against release key $test_pub"
installed_from v0.11.0-nightly.5 linux-amd64

# nightly_refused TAG MESSAGE: the pinned install of TAG stops with MESSAGE
# before any binary is downloaded.
nightly_refused() {
	if pinned "$1"; then fail "installed $1"; fi
	printed "$2"
	not_requested "/$1/aether-linux-amd64"
	untouched
}

host "a beta signed with the nightly key is refused"
channel_release v0.11.0-beta.1 beta "$tmp/nightly-key.pem"
nightly_refused v0.11.0-beta.1 'aether-release.json for v0.11.0-beta.1 is signed by a nightly key, but its channel is "beta", not nightly; not installing it'

host "a stable release signed with the nightly key is refused"
channel_release v0.11.0 stable "$tmp/nightly-key.pem"
nightly_refused v0.11.0 'aether-release.json for v0.11.0 is signed by a nightly key, but its channel is "stable", not nightly; not installing it'

host "a nightly-key manifest saying nightly for a stable tag is refused"
channel_release v0.11.0 nightly "$tmp/nightly-key.pem"
nightly_refused v0.11.0 "aether-release.json for v0.11.0 is signed by a nightly key, but v0.11.0 is not a nightly tag (vX.Y.Z-nightly.N); not installing it"

host "a nightly-key manifest saying beta for a nightly tag is refused"
channel_release v0.11.0-nightly.5 beta "$tmp/nightly-key.pem"
nightly_refused v0.11.0-nightly.5 'aether-release.json for v0.11.0-nightly.5 is signed by a nightly key, but its channel is "beta", not nightly; not installing it'

host "a nightly signed with an unknown key is refused"
channel_release v0.11.0-nightly.5 nightly "$tmp/other-key.pem"
nightly_refused v0.11.0-nightly.5 "aether-release.json for v0.11.0-nightly.5 is not signed by a trusted release key; not installing it"

host "a nightly-key manifest with a second channel key is refused"
channel_release v0.11.0-nightly.5 nightly "$tmp/nightly-key.pem" '{ print } /^  "build": 7,$/ { print "  \"channel\": \"beta\"," }'
nightly_refused v0.11.0-nightly.5 'aether-release.json for v0.11.0-nightly.5 is signed by a nightly key, but its top-level key "channel" repeats; not installing it'

host "a nightly-key manifest with an escaped channel key is refused"
channel_release v0.11.0-nightly.5 nightly "$tmp/nightly-key.pem" '{ print } /^  "build": 7,$/ { print "  \"ch\\u0061nnel\": \"beta\"," }'
bs='\'
nightly_refused v0.11.0-nightly.5 "aether-release.json for v0.11.0-nightly.5 is signed by a nightly key, but its top-level key \"ch${bs}u0061nnel\" is not lowercase ASCII; not installing it"

host "a nightly-key manifest with a miscased channel key is refused"
channel_release v0.11.0-nightly.5 nightly "$tmp/nightly-key.pem" '{ print } /^  "build": 7,$/ { print "  \"Channel\": \"beta\"," }'
nightly_refused v0.11.0-nightly.5 'aether-release.json for v0.11.0-nightly.5 is signed by a nightly key, but its top-level key "Channel" is not lowercase ASCII; not installing it'

host "a nightly-key manifest with text after the object is refused"
channel_release v0.11.0-nightly.5 nightly "$tmp/nightly-key.pem" '{ print } END { print "{\"channel\": \"beta\"}" }'
nightly_refused v0.11.0-nightly.5 "aether-release.json for v0.11.0-nightly.5 is signed by a nightly key, but it is not valid JSON: text follows the object; not installing it"

host "a nightly-key manifest without a positive build is refused"
channel_release v0.11.0-nightly.5 nightly "$tmp/nightly-key.pem" '{ sub(/^  "build": 7,$/, "  \"build\": 0,"); print }'
nightly_refused v0.11.0-nightly.5 "aether-release.json for v0.11.0-nightly.5 is signed by a nightly key, but its build is 0, not a positive whole number; not installing it"

host "an older release's signed manifest replayed under a new tag"
make_release v0.7.0-alpha.11
make_release v0.7.0-alpha.12
cp "$fixtures/releases/v0.7.0-alpha.11/aether-release.json" "$fixtures/releases/v0.7.0-alpha.11/aether-release.json.sig" \
	"$fixtures/releases/v0.7.0-alpha.12/"
set_latest v0.7.0-alpha.12
api v0.7.0-alpha.12: v0.7.0-alpha.11:
if latest_install; then fail "a replayed manifest installed"; fi
printed "aether-release.json fetched for v0.7.0-alpha.12 describes v0.7.0-alpha.11; not installing it"
not_requested "https://api.github.com/"
untouched

host "checksums.txt disagreeing with the signed manifest"
make_release v0.7.0-alpha.12
sed "s/^[0-9a-f]* \( aether-linux-amd64\)$/$(printf '%064d' 0) \1/" "$fixtures/releases/v0.7.0-alpha.12/checksums.txt" >"$tmp/sums"
mv "$tmp/sums" "$fixtures/releases/v0.7.0-alpha.12/checksums.txt"
set_latest v0.7.0-alpha.12
if latest_install; then fail "disagreeing checksums installed"; fi
printed "aether-release.json and checksums.txt for v0.7.0-alpha.12 disagree about aether-linux-amd64"
untouched

host "an interrupted download leaves the existing install untouched"
make_release v0.7.0-alpha.11
make_release v0.7.0-alpha.12
set_latest v0.7.0-alpha.12
api v0.7.0-alpha.12: v0.7.0-alpha.11:
if STUB_CUT=aether-server-linux-amd64 latest_install; then fail "an interrupted download installed"; fi
printed "curl: (18) transfer closed"
printed "(curl exit 18)"
not_requested "https://api.github.com/"
untouched

host "a download that ends early without an error is a size mismatch"
make_release v0.7.0-alpha.12
set_latest v0.7.0-alpha.12
if STUB_SHORT=aether-linux-amd64 latest_install; then fail "a short download installed"; fi
printed "size mismatch for aether-linux-amd64 v0.7.0-alpha.12"
not_requested "https://api.github.com/"
untouched

host "a failed rename after the server was replaced says what changed"
make_release v0.7.0-alpha.12
set_latest v0.7.0-alpha.12
if STUB_MV_FAIL=aether latest_install; then fail "a failed rename succeeded"; fi
installed_from v0.7.0-alpha.12 linux-amd64 aether-server
[ "$(cat "$bindir/aether")" = "old cli" ] || fail "the CLI was replaced"
printed "stopped while replacing binaries; now v0.7.0-alpha.12: $bindir/aether-server; still the previous version: aether"
no_staged

host "a binary the CDN has not caught up with is retried"
make_release v0.7.0-alpha.12
set_latest v0.7.0-alpha.12
STUB_404_ONCE=aether-linux-amd64 latest_install || fail "installer exited non-zero"
ran "sleep 2"
installed_from v0.7.0-alpha.12 linux-amd64

host "without OpenSSL 3 the signature check is skipped out loud"
make_release v0.7.0-alpha.12
set_latest v0.7.0-alpha.12
mkdir -p "$tmp/libressl"
cat >"$tmp/libressl/openssl" <<'EOF'
#!/bin/sh
[ "$1" = version ] && echo "LibreSSL 3.3.6" && exit 0
exit 1
EOF
chmod 0755 "$tmp/libressl/openssl"
PATH="$tmp/libressl:$PATH" latest_install || fail "installer exited non-zero"
printed "warning: aether-release.json.sig not verified: that needs OpenSSL 3 (found: LibreSSL 3.3.6); checking downloads against checksums.txt and aether-release.json only"
printed "verified aether-linux-amd64, aether-server-linux-amd64 against aether-release.json and checksums.txt, without a signature check"
installed_from v0.7.0-alpha.12 linux-amd64

host "an OpenSSL 3 that cannot check ed25519 shows its own error"
make_release v0.7.0-alpha.12
set_latest v0.7.0-alpha.12
mkdir -p "$tmp/no-ed25519"
cat >"$tmp/no-ed25519/openssl" <<EOF
#!/bin/sh
case "\$1" in
version) echo "OpenSSL 3.0.13 30 Jan 2024" ;;
pkeyutl) echo "pkeyutl: Error initializing context: unsupported algorithm ED25519" >&2 && exit 1 ;;
*) exec "$(command -v openssl)" "\$@" ;;
esac
EOF
chmod 0755 "$tmp/no-ed25519/openssl"
if PATH="$tmp/no-ed25519:$PATH" latest_install; then fail "installed without checking the signature"; fi
printed "cannot check aether-release.json.sig for v0.7.0-alpha.12 with OpenSSL 3.0.13 30 Jan 2024: pkeyutl: Error initializing context: unsupported algorithm ED25519"
not_printed "not signed by a trusted release key"
untouched

reset "a bin dir with a space in it"
make_release v0.7.0-alpha.12
set_latest v0.7.0-alpha.12
mkdir -p "$tmp/with space"
(
	unset AETHER_VERSION
	sh "$script" --role none --bin-dir "$tmp/with space"
) >"$out" 2>&1 || fail "installer exited non-zero"
grep -Fq "# release v0.7.0-alpha.12" "$tmp/with space/aether" || fail "the CLI did not land in the spaced directory"
for f in "$tmp/with space"/.*.install.*; do [ ! -e "$f" ] || fail "left $f behind"; done

host "pinned complete release installs without asking for latest"
make_release v0.7.0-alpha.11
mkdir -p "$fixtures/releases/v0.7.0-alpha.12"
set_latest v0.7.0-alpha.12
sh "$script" --role none --version v0.7.0-alpha.11 >"$out" 2>&1 || fail "installer exited non-zero"
installed_from v0.7.0-alpha.11 linux-amd64
not_requested "/releases/latest"
not_requested "https://api.github.com/"

host "pinned incomplete release fails without falling back"
make_release v0.7.0-alpha.11
mkdir -p "$fixtures/releases/v0.7.0-alpha.12"
set_latest v0.7.0-alpha.12
api v0.7.0-alpha.12: v0.7.0-alpha.11:
if sh "$script" --role none --version v0.7.0-alpha.12 >"$out" 2>&1; then fail "an incomplete pin installed"; fi
printed "v0.7.0-alpha.12 has no published checksums.txt; it may still be building or may have failed - not installing a different version"
not_requested "/v0.7.0-alpha.11/"
not_requested "https://api.github.com/"
untouched

host "pinned release with a manifest but no signature fails"
make_release v0.7.0-alpha.12
rm "$fixtures/releases/v0.7.0-alpha.12/aether-release.json.sig"
if sh "$script" --role none --version v0.7.0-alpha.12 >"$out" 2>&1; then fail "an unsigned manifest installed"; fi
printed "v0.7.0-alpha.12 has no published aether-release.json.sig; it may still be building"
untouched

host "pinned release missing this platform's binary fails"
make_release v0.7.0-alpha.12
rm "$fixtures/releases/v0.7.0-alpha.12/aether-server-linux-amd64"
if sh "$script" --role none --version v0.7.0-alpha.12 >"$out" 2>&1; then fail "a partial pin installed"; fi
printed "v0.7.0-alpha.12 has no published aether-server-linux-amd64; it may still be building or may have failed - not installing a different version"
untouched

host "pinned release from before signing installs on checksums.txt alone"
make_release v0.7.0-alpha.11
rm "$fixtures/releases/v0.7.0-alpha.11/aether-release.json" "$fixtures/releases/v0.7.0-alpha.11/aether-release.json.sig"
sh "$script" --role none --version v0.7.0-alpha.11 >"$out" 2>&1 || fail "installer exited non-zero"
printed "v0.7.0-alpha.11 has no signed aether-release.json (it predates release signing); verifying SHA-256 against checksums.txt only"
installed_from v0.7.0-alpha.11 linux-amd64

host "pinned release that must be signed, with both manifest files gone, fails"
make_release v0.7.0-alpha.12
rm "$fixtures/releases/v0.7.0-alpha.12/aether-release.json" "$fixtures/releases/v0.7.0-alpha.12/aether-release.json.sig"
if sh "$script" --role none --version v0.7.0-alpha.12 >"$out" 2>&1; then fail "an unsigned new release installed"; fi
printed "v0.7.0-alpha.12 has no published aether-release.json; it may still be building or may have failed - not installing a different version"
untouched

host "pinned release with a checksum mismatch fails"
make_release v0.7.0-alpha.11
rm "$fixtures/releases/v0.7.0-alpha.11/aether-release.json" "$fixtures/releases/v0.7.0-alpha.11/aether-release.json.sig"
tr 'a' 'b' <"$fixtures/releases/v0.7.0-alpha.11/aether-linux-amd64" >"$tmp/corrupt"
mv "$tmp/corrupt" "$fixtures/releases/v0.7.0-alpha.11/aether-linux-amd64"
if sh "$script" --role none --version v0.7.0-alpha.11 >"$out" 2>&1; then fail "a corrupt pin installed"; fi
printed "checksum mismatch for aether-linux-amd64 v0.7.0-alpha.11"
untouched

host "checksums.txt listing a binary twice fails"
make_release v0.7.0-alpha.12
grep ' aether-linux-amd64$' "$fixtures/releases/v0.7.0-alpha.12/checksums.txt" >"$tmp/dup"
cat "$tmp/dup" >>"$fixtures/releases/v0.7.0-alpha.12/checksums.txt"
if sh "$script" --role none --version v0.7.0-alpha.12 >"$out" 2>&1; then fail "a duplicate entry installed"; fi
printed "checksums.txt for v0.7.0-alpha.12 lists aether-linux-amd64 more than once"
untouched

host "a pinned tag that is not a tag is refused before any download"
if sh "$script" --role none --version ../v1 >"$out" 2>&1; then fail "a path installed"; fi
printed "invalid release tag ../v1"
[ ! -s "$reqs" ] || fail "an invalid tag was requested"
untouched

host "API rate limit"
mkdir -p "$fixtures/releases/v0.7.0-alpha.12"
set_latest v0.7.0-alpha.12
api v0.7.0-alpha.12:
echo 403 >"$fixtures/api.status"
printf 'x-ratelimit-limit: 60\r\nx-ratelimit-remaining: 0\r\nx-ratelimit-reset: 1792209652\r\n' >"$fixtures/api.headers"
printf '{"message": "API rate limit exceeded for 192.0.2.1."}\n' >"$fixtures/api.json"
if latest_install; then fail "installed through a rate limit"; fi
printed "GitHub API rate limit exceeded (HTTP 403 from https://api.github.com/repos/3xDevOps/cloudfield/releases?per_page=100, x-ratelimit-remaining: 0, x-ratelimit-reset: 1792209652); pass --version <tag> to install a specific release"
untouched

host "any other API error shows its status and message"
mkdir -p "$fixtures/releases/v0.7.0-alpha.12"
set_latest v0.7.0-alpha.12
api v0.7.0-alpha.12:
echo 403 >"$fixtures/api.status"
printf 'x-ratelimit-remaining: 41\r\n' >"$fixtures/api.headers"
printf '{\n  "message": "Repository access blocked"\n}\n' >"$fixtures/api.json"
if latest_install; then fail "installed through an API error"; fi
printed "GET https://api.github.com/repos/3xDevOps/cloudfield/releases?per_page=100: HTTP 403: Repository access blocked"
not_printed "rate limit"

host "a compact API error body still shows its message"
mkdir -p "$fixtures/releases/v0.7.0-alpha.12"
set_latest v0.7.0-alpha.12
api v0.7.0-alpha.12:
echo 403 >"$fixtures/api.status"
printf 'x-ratelimit-remaining: 41\r\n' >"$fixtures/api.headers"
printf '{"message":"You have exceeded a secondary rate limit","documentation_url":"https://docs.github.com/x"}' >"$fixtures/api.json"
if latest_install; then fail "installed through an API error"; fi
printed "HTTP 403: You have exceeded a secondary rate limit"

host "GitHub unreachable"
make_release v0.7.0-alpha.12
set_latest v0.7.0-alpha.12
if STUB_OFFLINE=1 latest_install; then fail "installed while offline"; fi
printed "curl: (6) Could not resolve host: github.com"
printed "cannot reach https://github.com/3xDevOps/cloudfield/releases/latest"
not_printed "no published release"
untouched

host "API unreachable"
mkdir -p "$fixtures/releases/v0.7.0-alpha.12"
set_latest v0.7.0-alpha.12
if STUB_OFFLINE_API=1 latest_install; then fail "installed with the API down"; fi
printed "curl: (6) Could not resolve host: api.github.com"
printed "cannot reach https://api.github.com/repos/3xDevOps/cloudfield/releases?per_page=100"
untouched

host "darwin/arm64 gets aether-darwin-arm64 and nothing else"
make_release v0.7.0-alpha.12
set_latest v0.7.0-alpha.12
STUB_OS=Darwin STUB_ARCH=arm64 latest_install || fail "installer exited non-zero"
installed_from v0.7.0-alpha.12 darwin-arm64
requested "/v0.7.0-alpha.12/aether-darwin-arm64"
not_requested "linux-"
[ "$(readlink "$bindir/cloudfield")" = aether ] || fail "macOS did not link cloudfield"
[ "$(cat "$bindir/aether-server")" = "old server" ] || fail "macOS replaced aether-server"

host "linux/amd64 gets both linux-amd64 binaries"
make_release v0.7.0-alpha.12
set_latest v0.7.0-alpha.12
latest_install || fail "installer exited non-zero"
installed_from v0.7.0-alpha.12 linux-amd64 aether
installed_from v0.7.0-alpha.12 linux-amd64 aether-server
not_requested "arm64"
not_requested "darwin"

host "linux/arm64 gets both linux-arm64 binaries"
make_release v0.7.0-alpha.12
set_latest v0.7.0-alpha.12
STUB_ARCH=aarch64 latest_install || fail "installer exited non-zero"
installed_from v0.7.0-alpha.12 linux-arm64 aether
installed_from v0.7.0-alpha.12 linux-arm64 aether-server

for pair in RELEASE_KEYS:releaseKeys NIGHTLY_KEYS:nightlyKeys; do
	sh_var="${pair%%:*}" go_var="${pair#*:}"
	case_name="$sh_var"
	go_keys="$(sed -n "/^var ${go_var}/,/^)/p" "$script_dir/../internal/selfupdate/keys.go" | grep -o '"[A-Za-z0-9+/]\{43\}="' | tr -d '"' | sort | tr '\n' ' ')"
	sh_keys="$(sed -n "s/^${sh_var}=\"\(.*\)\"\$/\1/p" "$script_dir/install.sh" | tr ' ' '\n' | sort | tr '\n' ' ')"
	[ -n "$go_keys" ] && [ "$go_keys" = "$sh_keys" ] ||
		fail "${sh_var} in install.sh ($sh_keys) differs from ${go_var} in internal/selfupdate/keys.go ($go_keys)"
done

# --- an unknown role is a usage error ------------------------------------

reset "--role bogus"
if sh "$script" --role bogus >"$out" 2>&1; then
	fail "an unknown role was accepted"
fi
printed "unknown role bogus"
[ ! -e "$bindir/aether" ] || fail "a bad role downloaded anything"

# --- help names the CLOUDFIELD_ variables --------------------------------

reset "--help"
sh "$script" --help >"$out" 2>&1 || fail "--help failed"
printed "CLOUDFIELD_VERSION"
printed "CLOUDFIELD_BIN_DIR"
printed "CLOUDFIELD_ROLE"
printed "AETHER_ form of each is still read"

echo "install-test: ok"
