#!/bin/sh
# Cloudfield installer: downloads released binaries from GitHub and puts them on
# PATH. Portable POSIX sh - no bash, no package manager, no dependencies
# beyond curl and a sha256 tool; OpenSSL 3, when present, checks the
# release signature.
#
#   curl -fsSL https://raw.githubusercontent.com/cloudfield-ai/cloudfield/main/scripts/install.sh | sh
#   curl -fsSL https://raw.githubusercontent.com/cloudfield-ai/cloudfield/main/scripts/install.sh | sh -s -- --client
#
# Flags (or the matching environment variables):
#   --version <tag>   CLOUDFIELD_VERSION      release tag; default: the newest
#                                             complete release
#   --bin-dir <dir>   CLOUDFIELD_BIN_DIR      install directory; default: /usr/local/bin,
#                                             or ~/.local/bin for the client role
#   --client          CLOUDFIELD_COMPONENTS=client   CLI only
#   --server          CLOUDFIELD_COMPONENTS=server   server only; the flag alone also
#                                             sets it up and starts it
#   --vm-server       another name for --server alone
#   --role <role>     CLOUDFIELD_ROLE         server | client | none
#
# The server binary is Linux-only by design. On macOS this installs the CLI.
#
# The script asks whether this machine is the server or a client. The answer
# picks what is installed and where: a client gets the CLI alone in
# ~/.local/bin, which the desktop app can replace on update without sudo. It
# then finishes that role's setup: `cloudfield-server setup` on a server,
# `cloudfield gui build` on a client, which then opens the app when run from a
# terminal on the desktop. Pass --role none to skip both.

set -eu

REPO="${CLOUDFIELD_REPO:-cloudfield-ai/cloudfield}"
BASE_URL="${CLOUDFIELD_BASE_URL:-https://github.com/${REPO}/releases/download}"
VERSION="${CLOUDFIELD_VERSION:-}"
BIN_DIR="${CLOUDFIELD_BIN_DIR:-}"
COMPONENTS="${CLOUDFIELD_COMPONENTS:-}"
ROLE="${CLOUDFIELD_ROLE:-}"
vm_server=no
server_flag=""
data_storage=""
file_size=""

# An explicit component choice - a flag, or CLOUDFIELD_COMPONENTS - also answers
# the role question. The platform default must not: macOS gets the client
# binary automatically and is still asked, with client as the answer Enter
# takes.
COMPONENTS_CHOSEN=no
[ -z "$COMPONENTS" ] || COMPONENTS_CHOSEN=yes

# Test seams. install-test.sh points these at a fake terminal and a fake unit
# file so the question and the post-setup check are covered without a pty or
# a writable /etc. They are not documented options.
TTY_PATH="${CLOUDFIELD_TTY:-/dev/tty}"
UNIT_PATH="${CLOUDFIELD_UNIT_PATH:-/etc/systemd/system/cloudfield-server.service}"
CONFIG_PATH="${CLOUDFIELD_CONFIG_PATH:-/etc/cloudfield/server.conf}"
SYSTEM_BIN_DIR="${CLOUDFIELD_SYSTEM_BIN_DIR:-/usr/local/bin}"

# Where the client CLI goes, and where the desktop launcher looks for it on
# its own (internal/localops/desktop.go).
USER_BIN_DIR="${HOME:-}/.local/bin"

die() {
	printf 'cloudfield install: %s\n' "$*" >&2
	exit 1
}

say() {
	printf 'cloudfield install: %s\n' "$*"
}

# https://no-color.org
c_cmd="" c_done="" c_dim="" c_off=""
if [ -t 1 ] && [ -z "${NO_COLOR:-}" ] && [ "${TERM:-}" != dumb ]; then
	c_cmd="$(printf '\033[1m\033[38;2;245;130;49m')"
	c_done="$(printf '\033[32m')"
	c_dim="$(printf '\033[2m')"
	c_off="$(printf '\033[0m')"
fi

while [ $# -gt 0 ]; do
	case "$1" in
	--version)
		[ $# -ge 2 ] || die "--version needs a value"
		VERSION="$2"
		shift 2
		;;
	--bin-dir)
		[ $# -ge 2 ] || die "--bin-dir needs a value"
		BIN_DIR="$2"
		shift 2
		;;
	--client)
		COMPONENTS="client"
		COMPONENTS_CHOSEN=yes
		shift
		;;
	--server)
		COMPONENTS="server"
		COMPONENTS_CHOSEN=yes
		server_flag=--server
		shift
		;;
	--vm-server)
		vm_server=yes
		server_flag=--vm-server
		shift
		;;
	--data-storage)
		[ $# -ge 2 ] || die "--data-storage needs a value"
		[ -z "$data_storage" ] || die "choose --data-storage only once"
		case "$2" in
		auto | existing | file | /dev/?*) data_storage="$2" ;;
		*) die "--data-storage needs auto, existing, file or a disk path under /dev" ;;
		esac
		shift 2
		;;
	--data-file-size-gib)
		[ $# -ge 2 ] || die "--data-file-size-gib needs a value"
		[ -z "$file_size" ] || die "choose --data-file-size-gib only once"
		case "$2" in
		"" | 0* | *[!0-9]*) die "--data-file-size-gib needs a positive whole number" ;;
		esac
		file_size="$2"
		shift 2
		;;
	--role)
		[ $# -ge 2 ] || die "--role needs a value"
		ROLE="$2"
		shift 2
		;;
	-h | --help)
		cat <<'EOF'
usage: install.sh [--version <tag>] [--bin-dir <dir>] [--client | --server]
                  [--role server|client|none]
       install.sh [--version <tag>] --server
                  [--data-storage auto|existing|file|/dev/DISK] [--data-file-size-gib N]

  --version   release tag to install, exactly that or nothing (default: the
              newest release with every asset this install needs published)
  --bin-dir   where to put the binaries (default: /usr/local/bin, or
              ~/.local/bin when the role is client)
  --client    install the cloudfield CLI only
  --server    install the server (cloudfield-server) only (Linux). Without
              --role or --bin-dir it is also set up and started, with each
              session in its own VM (x86-64)
  --vm-server another name for --server without --role or --bin-dir
  --data-storage  auto looks for an empty disk (default). A terminal
                  always asks first. Without one, choose existing,
                  /dev/DISK, or file with --data-file-size-gib N.
  --data-file-size-gib  reserve this many GiB with file or auto
  --role      what this machine is, skipping the question:
                server  both binaries into /usr/local/bin, then
                        `cloudfield-server setup`, which needs a terminal
                client  the CLI alone into ~/.local/bin, then
                        `cloudfield gui build`
                none    install into /usr/local/bin and stop

Without a role or component flag the script asks, or chooses --role none
when there is no terminal.

Environment equivalents: CLOUDFIELD_VERSION, CLOUDFIELD_BIN_DIR,
CLOUDFIELD_COMPONENTS (client|server|both), CLOUDFIELD_ROLE, CLOUDFIELD_REPO,
CLOUDFIELD_BASE_URL.
EOF
		exit 0
		;;
	*) die "unknown option $1" ;;
	esac
done

# --role or --bin-dir asks for less than a running server.
if [ "$vm_server$server_flag" = no--server ] && [ -z "$ROLE$BIN_DIR" ] && [ "$COMPONENTS" = server ]; then
	vm_server=yes
	COMPONENTS=""
fi
if [ "$vm_server" = yes ]; then
	[ -z "$ROLE$COMPONENTS" ] || die "--vm-server cannot be combined with a role or component choice"
	ROLE=server
	COMPONENTS=server
	data_storage="${data_storage:-auto}"
	case "$data_storage" in
	auto | file) ;;
	*) [ -z "$file_size" ] || die "--data-file-size-gib needs --data-storage file or auto" ;;
	esac
elif [ -n "$data_storage$file_size" ]; then
	die "storage flags need --server without --role or --bin-dir"
fi

ROLE="$(printf '%s' "$ROLE" | tr '[:upper:]' '[:lower:]')"
case "$ROLE" in
"" | server | client | none) ;;
*) die "unknown role ${ROLE} (use server, client, or none)" ;;
esac

command -v curl >/dev/null 2>&1 || die "need curl"

if command -v sha256sum >/dev/null 2>&1; then
	sha256_of() { sha256sum "$1" | cut -d' ' -f1; }
elif command -v shasum >/dev/null 2>&1; then
	sha256_of() { shasum -a 256 "$1" | cut -d' ' -f1; }
else
	die "need sha256sum or shasum to verify downloads"
fi

# --- platform ----------------------------------------------------------

os="$(uname -s)"
case "$os" in
Linux) os="linux" ;;
Darwin) os="darwin" ;;
*) die "unsupported OS $os (Windows clients: use scripts/install.ps1; see docs/client-install.md#windows-install-script)" ;;
esac

arch="$(uname -m)"
case "$arch" in
x86_64 | amd64) arch="amd64" ;;
aarch64 | arm64) arch="arm64" ;;
*) die "unsupported architecture $arch" ;;
esac

if [ -z "$COMPONENTS" ]; then
	# The server is Linux-only; elsewhere install the client.
	if [ "$os" = "linux" ]; then COMPONENTS="both"; else COMPONENTS="client"; fi
fi
if [ "$COMPONENTS" != "client" ] && [ "$os" != "linux" ]; then
	die "the server runs on Linux only; re-run with --client"
fi

# --- which role does this machine play? --------------------------------

# This script is normally piped into sh, so stdin is the script itself: a
# prompt that read stdin would swallow the rest of the installer. Every
# question and every interactive child therefore uses the terminal directly.
# The open is attempted rather than tested with `-r`: /dev/tty exists and
# looks readable inside a container or a cron job that has no controlling
# terminal, and only opening it says so. It is opened once, on fd 3, because
# reopening it per read would restart a non-terminal source from the top.
have_tty=no
if (exec 3<"$TTY_PATH") 2>/dev/null; then
	exec 3<"$TTY_PATH"
	have_tty=yes
fi

# Questions go to the terminal rather than stdout, so a run whose output is
# redirected to a file still shows what it is waiting for.
if [ "$have_tty" = yes ] && [ -c "$TTY_PATH" ] && (exec 4>"$TTY_PATH") 2>/dev/null; then
	exec 4>"$TTY_PATH"
else
	exec 4>&1
fi

ask() { echo "$*" >&4; }

# Runs a command with its stdin on the terminal - never on the script's own
# stdin, which is the script itself when this arrives through a pipe.
run_interactive() {
	interactive_status=0
	if [ "$have_tty" = yes ]; then
		"$@" <&3 || interactive_status=$?
	else
		"$@" </dev/null || interactive_status=$?
	fi
	# A POSIX shell cannot trap a signal that was ignored when it started.
	case "$interactive_status" in
	130 | 143) exit "$interactive_status" ;;
	esac
	return "$interactive_status"
}

# An explicit --client or --server, or CLOUDFIELD_COMPONENTS, already answered
# the question. The platform default did not, so macOS is still asked.
if [ -z "$ROLE" ] && [ "$COMPONENTS_CHOSEN" = yes ]; then
	case "$COMPONENTS" in
	client) ROLE="client" ;;
	server) ROLE="server" ;;
	esac
fi

if [ -z "$ROLE" ] && [ "$have_tty" = no ]; then
	# No terminal to ask on: CI, a provisioning script, a Dockerfile. Install
	# and stop, exactly as this script has always done.
	ROLE="none"
fi

if [ -z "$ROLE" ]; then
	# A Linux machine with a desktop session is more likely the computer
	# someone works at than the box agents run on.
	if [ "$COMPONENTS" != "client" ] && [ "$os" = "linux" ] &&
		[ -z "${DISPLAY:-}${WAYLAND_DISPLAY:-}" ]; then
		role_default="server"
	else
		role_default="client"
	fi
	ask ""
	ask "What is this machine?"
	ask "  ${c_cmd}server${c_off}   agents run here, each in its own virtual machine"
	ask "  ${c_cmd}client${c_off}   you work here and connect to a server"
	ask "  ${c_cmd}none${c_off}     only install the binaries"
	while [ -z "$ROLE" ]; do
		printf 'role [%s]: ' "$role_default" >&4
		if IFS= read -r reply <&3; then :; else
			# Terminal closed mid-question; take the default rather than spin.
			reply=""
			ask ""
		fi
		case "$(printf '%s' "$reply" | tr '[:upper:]' '[:lower:]')" in
		"") ROLE="$role_default" ;;
		s | server) ROLE="server" ;;
		c | client) ROLE="client" ;;
		n | none) ROLE="none" ;;
		*) ask "  answer server, client, or none" ;;
		esac
	done
fi

# The platform default asked for both binaries before the role was known. A
# client answer makes cloudfield-server irrelevant, and worse than useless next to
# the CLI: `cloudfield update` treats it as proof this box is a server, so every
# update pulls a server binary this machine never runs and the dashboard asks
# for a `systemctl restart cloudfield-server` that no unit backs. An explicit
# --client, --server or CLOUDFIELD_COMPONENTS still decides for itself.
if [ "$ROLE" = client ] && [ "$COMPONENTS_CHOSEN" = no ]; then
	COMPONENTS="client"
fi

# --- destination -------------------------------------------------------

# A trailing slash would make the PATH check miss and the shadow check below
# compare the install directory against itself.
while [ "$BIN_DIR" != "/" ] && [ "${BIN_DIR%/}" != "$BIN_DIR" ]; do
	BIN_DIR="${BIN_DIR%/}"
done

sudo=""
if [ "$vm_server" = yes ]; then
	[ "$arch" = amd64 ] || die "$server_flag needs an x86-64 host, because each session runs in a VM. To run sessions in containers, pass --server --role none, then run: sudo cloudfield-server install --session-runtime docker"
	if [ -e "$UNIT_PATH" ] && ! grep -Eqs '^[[:space:]]*session-runtime[[:space:]]*=[[:space:]]*vm[[:space:]]*$' "$CONFIG_PATH"; then
		die "a server that does not run sessions in VMs is already installed here, so nothing was changed. Update it with: sudo cloudfield-server update"
	fi
	if [ "$have_tty" = no ] && { [ "$data_storage" = auto ] || { [ "$data_storage" = file ] && [ -z "$file_size" ]; }; }; then
		die "Without a terminal, pass --data-storage existing, --data-storage /dev/DISK or --data-storage file --data-file-size-gib N."
	fi
	[ "${BIN_DIR:-$SYSTEM_BIN_DIR}" = "$SYSTEM_BIN_DIR" ] ||
		die "--vm-server needs $SYSTEM_BIN_DIR because the service starts the server there"
	BIN_DIR=""
fi
if [ -n "$BIN_DIR" ]; then
	# An explicit --bin-dir or CLOUDFIELD_BIN_DIR wins over the role.
	if [ "${CLOUDFIELD_APP_INSTALL:-}" != 1 ] && [ ! -w "$BIN_DIR" ] && [ -d "$BIN_DIR" ] && command -v sudo >/dev/null 2>&1; then
		sudo="sudo"
	fi
elif [ "$ROLE" = client ]; then
	# The desktop app's Update button replaces this binary from the gateway,
	# which runs as you. A root-owned binary in /usr/local/bin turns that
	# button into "run `sudo cloudfield update`" on every default Linux install.
	[ -n "${HOME:-}" ] || die "HOME is not set; pass --bin-dir <dir>"
	BIN_DIR="$USER_BIN_DIR"
else
	BIN_DIR="$SYSTEM_BIN_DIR"
	if [ "$(id -u)" -ne 0 ]; then
		if command -v sudo >/dev/null 2>&1; then
			sudo="sudo"
			if [ "$vm_server" = yes ] && [ "$have_tty" = no ]; then sudo="sudo -n"; fi
		else
			[ "$vm_server" = no ] || die "$server_flag needs root or sudo"
			[ -n "${HOME:-}" ] ||
				die "server installation needs root or sudo, and HOME is not set; pass --bin-dir <dir>"
			BIN_DIR="$USER_BIN_DIR"
			say "server installation needs root or sudo; using ${BIN_DIR}"
		fi
	fi
fi
if [ "$vm_server" = yes ]; then
	[ -d "$BIN_DIR" ] || die "$server_flag needs the system directory $BIN_DIR"
elif ! $sudo mkdir -p "$BIN_DIR"; then
	[ -n "$sudo" ] || die "cannot create ${BIN_DIR}"
	if [ "$COMPONENTS" = client ]; then
		die "cannot create ${BIN_DIR} with sudo. To install only the cloudfield CLI, without sudo, run:
  curl -fsSL https://raw.githubusercontent.com/${REPO}/main/scripts/install.sh | sh -s -- --client --role none --bin-dir \"\$HOME/.local/bin\""
	fi
	die "cannot create ${BIN_DIR} with sudo. Installing the server needs root, passwordless sudo, or a terminal where sudo can ask for the password: rerun as root, or over \`ssh -t\`"
fi

# --- download and verify -----------------------------------------------

# The ed25519 keys a release manifest may be signed with. Keep this list
# identical to releaseKeys in internal/selfupdate/keys.go; install-test.sh
# fails when they differ.
RELEASE_KEYS="J+AIq6GUVbRtEQ1ORqKJe3uh9JhvZkEQJQtYpxKbxD8= qBaLDY6+CjWM7/ClE0Ij2dkkWKhLzcUoqPLWXf+Je0Y="
# The keys nightly manifests are signed with. A nightly key verifies only a
# manifest that signs channel nightly for the -nightly.N tag the person
# named with --version or CLOUDFIELD_VERSION, never on the default path.
# Keep this list identical to nightlyKeys in internal/selfupdate/keys.go.
NIGHTLY_KEYS="Yh3xrJmdB5diD+Xx5TkFWbd3Uwk5fWBCZXSYBrlewYc="

# Every release from this tag on is signed. Two missing manifest files say
# nothing about a release's age: a release being published, or one whose
# manifest was deleted, looks the same. Only an older tag may install on
# checksums.txt alone.
SIGNED_SINCE="v0.7.0-alpha.12"

API_URL="https://api.github.com/repos/${REPO}/releases?per_page=100"

tmp="$(mktemp -d)"
staged=no
replacing=no replaced="" pending=""
cleanup() {
	rm -rf "$tmp"
	if [ "$staged" = yes ]; then
		for name in $names; do $sudo rm -f "${BIN_DIR}/.${name}.install.$$"; done
	fi
	if [ "$replacing" = yes ]; then
		echo "cloudfield install: stopped while replacing binaries; now ${VERSION}: ${replaced:-none}; still the previous version: ${pending}" >&2
	fi
}
trap cleanup EXIT
trap 'cleanup; exit 130' INT
trap 'cleanup; exit 143' TERM

case "$COMPONENTS" in
client) names="cloudfield" ;;
server) names="cloudfield-server" ;;
both) names="cloudfield cloudfield-server" ;;
*) die "unknown component set ${COMPONENTS}" ;;
esac
assets=""
for name in $names; do assets="${assets:+$assets }${name}-${os}-${arch}"; done

curl_get() {
	curl -sS --fail -L --proto =https --proto-redir =https --connect-timeout 20 --retry 3 "$@"
}

# get URL FILE saves URL to FILE. It returns 1 only for a 404, an asset that
# is not published; any other failure is fatal, never a reason to fall back.
get() {
	http_status="$(curl_get -o "$2" -w '%{http_code}' "$1" 2>"$tmp/curl.err")" && return 0
	rc=$?
	[ "$rc" = 22 ] && [ "$http_status" = 404 ] && return 1
	cat "$tmp/curl.err" >&2
	if [ "$rc" = 22 ]; then
		die "cannot download $1: HTTP ${http_status}"
	fi
	die "cannot download $1 (curl exit ${rc})"
}

# A binary checksums.txt already lists can 404 for a few seconds while the
# release CDN catches up.
get_binary() {
	tries=0
	until get "$1" "$2"; do
		tries=$((tries + 1))
		[ "$tries" -le 3 ] || return 1
		sleep 2
	done
}

checksum_of() {
	awk -v a="$2" '$2 == a || $2 == "*" a { print $1 }' "$1"
}

# manifest_field FILE ASSET FIELD reads one field of one asset entry. The
# manifest is json.MarshalIndent output, one key per line; anything else
# reads as empty and fails the cross-check below.
manifest_field() {
	awk -v key="\"$2\":" -v field="\"$3\":" '
		index($0, key) == match($0, /[^ \t]/) && index($0, key) { inside = 1; next }
		inside && /}/ { exit }
		inside && index($0, field) {
			v = $0
			sub(/^[^:]*:[ \t]*/, "", v)
			gsub(/[", \t\r]/, "", v)
			print v
			exit
		}
	' "$1"
}

manifest_top() {
	sed -n "s/^  \"$2\": \"*\([^\",]*\)\"*,*\$/\1/p" "$1" | head -1
}

openssl_major() {
	command -v openssl >/dev/null 2>&1 || return 1
	openssl version 2>/dev/null | awk '$1 == "OpenSSL" { split($2, v, "."); print v[1] + 0; exit }'
}

# nightly_refusal FILE TAG prints why the manifest FILE, signed by a nightly
# key, is not a nightly release of TAG, and fails; it succeeds silently when
# it is. It applies VerifyManifest's rule for a nightly-key signature to the
# signed bytes: a repeated top-level key, a top-level key that is not plain
# lowercase ASCII (so no escape or case variant can alias channel or
# version), malformed JSON and control bytes outside strings are refused.
nightly_refusal() {
	if [ "$(tr -d '\000-\010\013\014\016-\037' <"$1" | wc -c)" -ne "$(wc -c <"$1")" ]; then
		echo "it contains control characters"
		return 1
	fi
	LC_ALL=C awk -v tag="$2" '
		BEGIN { RS = "\001" }
		{ doc = doc $0 }
		function fail(why) { print why; exit 1 }
		function str(    j, c, e) {
			j = i + 1
			for (;;) {
				c = substr(doc, j, 1)
				if (c == "") fail("it is not valid JSON: a string does not end")
				if (c == "\"") break
				if (c != "\\") { j++; continue }
				e = substr(doc, j + 1, 1)
				if (e != "" && index("\"\\/bfnrt", e)) j += 2
				else if (e == "u" && substr(doc, j + 2, 4) ~ /^[0-9A-Fa-f][0-9A-Fa-f][0-9A-Fa-f][0-9A-Fa-f]$/) j += 6
				else fail("it is not valid JSON: a string has a bad escape")
			}
			s = substr(doc, i + 1, j - i - 1)
			i = j + 1
		}
		function close_() {
			depth--
			i++
			state = depth == 0 ? "end" : "next"
		}
		function show(v) {
			if (v == "") return "missing"
			if (v ~ /^string /) return "\"" substr(v, 8) "\""
			if (v ~ /^literal /) return substr(v, 9)
			return "an object or array"
		}
		function whole(v, min) {
			return v ~ /^literal (0|[1-9][0-9]*)$/ && length(v) <= 26 && substr(v, 9) + 0 >= min
		}
		END {
			n = length(doc)
			i = 1
			depth = 0
			state = "value"
			bad = "it is not valid JSON"
			while (i <= n) {
				c = substr(doc, i, 1)
				if (c == " " || c == "\t" || c == "\n" || c == "\r") { i++; continue }
				if (state == "end") fail("it is not valid JSON: text follows the object")
				if (state == "colon") {
					if (c != ":") fail(bad)
					i++
					state = "value"
					continue
				}
				if (state == "key" || state == "key or end") {
					if (c == "}" && state == "key or end") { close_(); continue }
					if (c != "\"") fail(bad)
					str()
					if (depth == 1) {
						if (s !~ /^[a-z0-9_]+$/) fail("its top-level key \"" s "\" is not lowercase ASCII")
						if (s in val) fail("its top-level key \"" s "\" repeats")
						key = s
					}
					state = "colon"
					continue
				}
				if (state == "next") {
					if (c == ",") { i++; state = type[depth] == "o" ? "key" : "value"; continue }
					if ((c == "}" && type[depth] == "o") || (c == "]" && type[depth] == "a")) { close_(); continue }
					fail(bad)
				}
				if (c == "]" && state == "value or end") { close_(); continue }
				if (depth == 0 && c != "{") fail("it is not a JSON object")
				if (c == "{" || c == "[") {
					if (depth == 1) val[key] = "composite"
					depth++
					type[depth] = c == "{" ? "o" : "a"
					state = c == "{" ? "key or end" : "value or end"
					i++
					continue
				}
				if (c == "\"") {
					str()
					v = "string " s
				} else if (match(substr(doc, i, 64), /^(-?(0|[1-9][0-9]*)(\.[0-9]+)?([eE][+-]?[0-9]+)?|true|false|null)/)) {
					v = "literal " substr(doc, i, RLENGTH)
					i += RLENGTH
				} else fail(bad)
				if (depth == 1) val[key] = v
				state = "next"
			}
			if (state != "end") fail(depth == 0 ? "it is not a JSON object" : "it is not valid JSON: the object does not end")
			if (val["schema"] != "literal 1") fail("its schema is " show(val["schema"]) "; this installer reads schema 1")
			if (val["version"] != "string " tag) fail("it describes " show(val["version"]) ", not " tag)
			if (val["channel"] != "string nightly") fail("its channel is " show(val["channel"]) ", not nightly")
			split(tag, part, /[.-]/)
			if (tag !~ /^v(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)-nightly\.[1-9][0-9]*$/ ||
				length(part[1]) > 19 || length(part[2]) > 18 || length(part[3]) > 18)
				fail(tag " is not a nightly tag (vX.Y.Z-nightly.N)")
			if (!whole(val["build"], 1)) fail("its build is " show(val["build"]) ", not a positive whole number")
			if (("hotfix" in val) && !whole(val["hotfix"], 0)) fail("its hotfix is " show(val["hotfix"]) ", not a whole number")
		}
	' "$1"
}

# verify_signature DIR TAG checks DIR/cloudfield-release.json.sig against
# RELEASE_KEYS, then, only when TAG is the tag the person named, against
# NIGHTLY_KEYS. It returns 1, having said why, when this machine has no
# OpenSSL 3 to check it with; a signature that does not verify is fatal.
verify_signature() {
	major="$(openssl_major)" || major=""
	if [ -z "$major" ] || [ "$major" -lt 3 ]; then
		found="no openssl"
		command -v openssl >/dev/null 2>&1 && found="$(openssl version 2>&1 | head -1)"
		say "warning: cloudfield-release.json.sig not verified: that needs OpenSSL 3 (found: ${found}); checking downloads against checksums.txt and cloudfield-release.json only"
		return 1
	fi
	if ! openssl base64 -d -A -in "$1/cloudfield-release.json.sig" -out "$1/sig.bin" 2>/dev/null ||
		[ "$(wc -c <"$1/sig.bin")" -ne 64 ]; then
		die "cloudfield-release.json.sig for $2 is not a base64 ed25519 signature; not installing it"
	fi
	for key in $RELEASE_KEYS; do
		if signed_with "$key" "$1" "$2"; then
			say "verified cloudfield-release.json.sig for $2 against release key ${key}"
			return 0
		fi
	done
	nightly=""
	[ "$2" != "$named" ] || nightly="$NIGHTLY_KEYS"
	for key in $nightly; do
		signed_with "$key" "$1" "$2" || continue
		why="$(nightly_refusal "$1/cloudfield-release.json" "$2")" ||
			die "cloudfield-release.json for $2 is signed by a nightly key, but ${why:-it cannot be read}; not installing it"
		say "verified cloudfield-release.json.sig for $2 against nightly key ${key}"
		return 0
	done
	die "cloudfield-release.json for $2 is not signed by a trusted release key; not installing it"
}

# signed_with KEY DIR TAG is true when KEY signed DIR/cloudfield-release.json.
# Any failure other than a signature that does not verify is fatal.
signed_with() {
	printf -- '-----BEGIN PUBLIC KEY-----\nMCowBQYDK2VwAyEA%s\n-----END PUBLIC KEY-----\n' "$1" >"$2/key.pem"
	if err="$(openssl pkeyutl -verify -pubin -inkey "$2/key.pem" -rawin \
		-in "$2/cloudfield-release.json" -sigfile "$2/sig.bin" 2>&1)"; then
		return 0
	fi
	case "$err" in
	*"Signature Verification Failure"*) return 1 ;;
	esac
	die "cannot check cloudfield-release.json.sig for $3 with $(openssl version): ${err}"
}

# prepare TAG downloads and verifies every asset this install needs from TAG
# into $tmp/TAG. It returns 1, with the absent file in $missing and a reason
# in $why, when TAG is not fully published. Integrity failures are fatal.
prepare() {
	tag="$1"
	dir="$tmp/$1"
	url="${BASE_URL}/$1"
	missing="" why=""
	mkdir -p "$dir" || die "cannot create ${dir}"
	if ! get "$url/checksums.txt" "$dir/checksums.txt"; then
		missing="checksums.txt" why="no checksums.txt"
		return 1
	fi
	signed=no
	get "$url/cloudfield-release.json" "$dir/cloudfield-release.json" && signed=manifest
	if get "$url/cloudfield-release.json.sig" "$dir/cloudfield-release.json.sig"; then
		[ "$signed" = manifest ] || { missing="cloudfield-release.json" why="no cloudfield-release.json"; return 1; }
		signed=yes
	elif [ "$signed" = manifest ]; then
		missing="cloudfield-release.json.sig" why="no cloudfield-release.json.sig"
		return 1
	elif signing_required "$tag"; then
		missing="cloudfield-release.json" why="no cloudfield-release.json"
		return 1
	fi
	if [ "$signed" = yes ]; then
		[ "$(manifest_top "$dir/cloudfield-release.json" schema)" = 1 ] ||
			die "cloudfield-release.json for ${tag} is not schema 1; this installer reads schema 1"
		[ "$(manifest_top "$dir/cloudfield-release.json" version)" = "$tag" ] ||
			die "cloudfield-release.json fetched for ${tag} describes $(manifest_top "$dir/cloudfield-release.json" version); not installing it"
		if verify_signature "$dir" "$tag"; then
			verified="the signed cloudfield-release.json and checksums.txt"
		else
			verified="cloudfield-release.json and checksums.txt, without a signature check"
		fi
	else
		say "${tag} has no signed cloudfield-release.json (it predates release signing); verifying SHA-256 against checksums.txt only"
		verified="checksums.txt only"
	fi
	for asset in $assets; do
		[ -z "$(checksum_of "$dir/checksums.txt" "$asset")" ] || continue
		if [ "$signed" = yes ] && [ -n "$(manifest_field "$dir/cloudfield-release.json" "$asset" sha256)" ]; then
			die "cloudfield-release.json for ${tag} lists ${asset} but checksums.txt does not; not installing it"
		fi
		missing="$asset" why="checksums.txt does not list $asset"
		return 1
	done
	for asset in $assets; do
		want="$(checksum_of "$dir/checksums.txt" "$asset")"
		[ "$(printf '%s\n' "$want" | wc -l)" -eq 1 ] ||
			die "checksums.txt for ${tag} lists ${asset} more than once"
		case "$want" in
		*[!0-9a-f]*) die "checksums.txt for ${tag} has a malformed entry for ${asset}" ;;
		esac
		[ "${#want}" -eq 64 ] || die "checksums.txt for ${tag} has a malformed entry for ${asset}"
		size=""
		if [ "$signed" = yes ]; then
			[ "$(manifest_field "$dir/cloudfield-release.json" "$asset" sha256)" = "$want" ] ||
				die "cloudfield-release.json and checksums.txt for ${tag} disagree about ${asset}; not installing it"
			size="$(manifest_field "$dir/cloudfield-release.json" "$asset" size)"
		fi
		say "downloading ${asset} ${tag}"
		if ! get_binary "$url/$asset" "$dir/$asset"; then
			missing="$asset" why="no $asset"
			return 1
		fi
		if [ -n "$size" ]; then
			got="$(wc -c <"$dir/$asset" | tr -d ' ')"
			[ "$got" = "$size" ] ||
				die "size mismatch for ${asset} ${tag}: expected ${size} bytes, got ${got} (truncated download?)"
		fi
		got="$(sha256_of "$dir/$asset")"
		[ "$want" = "$got" ] || die "checksum mismatch for ${asset} ${tag}: expected ${want}, got ${got}"
	done
	say "verified $(echo "$assets" | sed 's/ /, /g') against ${verified}"
}

valid_tag() {
	case "$1" in
	"" | [!A-Za-z0-9]* | *[!A-Za-z0-9._+-]*) return 1 ;;
	esac
}

resolve_latest() {
	latest="$(curl_get -o /dev/null -w '%{url_effective}' \
		"https://github.com/${REPO}/releases/latest" 2>"$tmp/curl.err")" || {
		cat "$tmp/curl.err" >&2
		die "cannot reach https://github.com/${REPO}/releases/latest"
	}
	latest="${latest##*/}"
	case "$latest" in
	"" | releases | latest) die "no published release found for ${REPO}; pass --version <tag>" ;;
	esac
	valid_tag "$latest" || die "the latest release redirect named an invalid tag: ${latest}"
}

SEMVER_AWK='
	function semver(t) {
		return t ~ /^v?(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)(-[0-9A-Za-z.-]+)?(\+[0-9A-Za-z.-]+)?$/
	}
	function cmpid(a, b) {
		if (a ~ /^[0-9]+$/ && b ~ /^[0-9]+$/) return (a + 0 < b + 0) ? -1 : (a + 0 > b + 0)
		if (a ~ /^[0-9]+$/) return -1
		if (b ~ /^[0-9]+$/) return 1
		return (a < b) ? -1 : (a > b)
	}
	function cmp(a, b,    pa, pb, na, nb, i, c, ma, mb) {
		sub(/^v/, "", a); sub(/^v/, "", b); sub(/\+.*/, "", a); sub(/\+.*/, "", b)
		pa = index(a, "-") ? substr(a, index(a, "-") + 1) : ""
		pb = index(b, "-") ? substr(b, index(b, "-") + 1) : ""
		if (index(a, "-")) a = substr(a, 1, index(a, "-") - 1)
		if (index(b, "-")) b = substr(b, 1, index(b, "-") - 1)
		split(a, ma, "."); split(b, mb, ".")
		for (i = 1; i <= 3; i++) if ((c = cmpid(ma[i], mb[i])) != 0) return c
		if (pa == "" || pb == "") return (pa == pb) ? 0 : (pa == "" ? 1 : -1)
		na = split(pa, ma, "."); nb = split(pb, mb, ".")
		for (i = 1; i <= na && i <= nb; i++) if ((c = cmpid(ma[i], mb[i])) != 0) return c
		return (na < nb) ? -1 : (na > nb)
	}
'

# signing_required TAG is true for a tag at or after SIGNED_SINCE, and for
# any tag that is not semver.
signing_required() {
	LC_ALL=C awk -v t="$1" -v s="$SIGNED_SINCE" "$SEMVER_AWK"'
		BEGIN { exit !(!semver(t) || cmp(t, s) >= 0) }'
}

semver_lt() {
	LC_ALL=C awk -v a="$1" -v b="$2" "$SEMVER_AWK"'
		BEGIN { exit !(semver(a) && semver(b) && cmp(a, b) < 0) }'
}

# Prints "tag asset asset ..." for every published, non-prerelease release
# with a semver tag in the GitHub API's JSON, newest version first. A
# tokenizer rather than a line match: it holds for compact and indented JSON
# and for release notes that contain anything at all.
parse_releases() {
	LC_ALL=C awk "$SEMVER_AWK"'
		BEGIN { RS = "\001" }
		{ doc = doc $0 }
		function scalar(v) {
			if (depth == 2) {
				if (key[2] == "tag_name") tag = v
				else if (key[2] == "draft") draft = v
				else if (key[2] == "prerelease") pre = v
			} else if (depth == 4 && key[2] == "assets" && key[4] == "name") {
				names = names " " v
			}
		}
		function open_(t) {
			depth++; type[depth] = t; key[depth] = ""
			if (depth == 2) { tag = ""; draft = ""; pre = ""; names = "" }
		}
		function close_() {
			if (depth == 2 && type[1] == "a" && draft == "false" && pre == "false" && semver(tag))
				rel[++n] = tag names
			depth--
		}
		END {
			# BWK awk, the macOS one, also splits on newlines below.
			gsub(/\n/, " ", doc)
			gsub(/\\\\/, "", doc)
			gsub(/\\"/, "", doc)
			parts = split(doc, piece, "\"")
			for (p = 1; p <= parts; p++) {
				if (p % 2 == 0) {
					rest = piece[p + 1]
					sub(/^[ \t\r\n]*/, "", rest)
					if (type[depth] == "o" && substr(rest, 1, 1) == ":") key[depth] = piece[p]
					else scalar(piece[p])
					continue
				}
				s = piece[p]
				while (s != "") {
					c = substr(s, 1, 1)
					if (c == "{") open_("o")
					else if (c == "[") open_("a")
					else if (c == "}" || c == "]") close_()
					else if (c ~ /[a-z0-9-]/) {
						match(s, /^[a-z0-9.eE+-]+/)
						scalar(substr(s, 1, RLENGTH))
						s = substr(s, RLENGTH + 1)
						continue
					}
					s = substr(s, 2)
				}
			}
			for (i = 2; i <= n; i++)
				for (j = i; j > 1; j--) {
					split(rel[j], x, " "); split(rel[j - 1], y, " ")
					if (cmp(x[1], y[1]) <= 0) break
					t = rel[j]; rel[j] = rel[j - 1]; rel[j - 1] = t
				}
			for (i = 1; i <= n; i++) print rel[i]
		}
	' "$1"
}

list_releases() {
	api_status="$(curl -sS -L --proto =https --proto-redir =https --connect-timeout 20 --retry 3 \
		-H 'Accept: application/vnd.github+json' -D "$tmp/api.headers" -o "$tmp/api.json" \
		-w '%{http_code}' "$API_URL" 2>"$tmp/curl.err")" || {
		cat "$tmp/curl.err" >&2
		die "cannot reach ${API_URL}"
	}
	[ "$api_status" = 200 ] && return 0
	if [ "$api_status" = 403 ] || [ "$api_status" = 429 ]; then
		remaining="$(tr -d '\r' <"$tmp/api.headers" | awk -F': *' 'tolower($1) == "x-ratelimit-remaining" { v = $2 } END { print v }')"
		if [ "$remaining" = 0 ]; then
			reset="$(tr -d '\r' <"$tmp/api.headers" | awk -F': *' 'tolower($1) == "x-ratelimit-reset" { v = $2 } END { print v }')"
			die "GitHub API rate limit exceeded (HTTP ${api_status} from ${API_URL}, x-ratelimit-remaining: 0, x-ratelimit-reset: ${reset}); pass --version <tag> to install a specific release"
		fi
	fi
	message="$(sed -n 's/.*"message": *"\([^"]*\)".*/\1/p' "$tmp/api.json" | head -1)"
	die "GET ${API_URL}: HTTP ${api_status}${message:+: $message}"
}

named="$VERSION"
if [ -n "$VERSION" ]; then
	valid_tag "$VERSION" || die "invalid release tag ${VERSION}"
	say "installing ${VERSION} for ${os}/${arch}"
	if ! prepare "$VERSION"; then
		detail=""
		case "$why" in "checksums.txt does not list"*) detail=" (checksums.txt does not list it)" ;; esac
		die "${VERSION} has no published ${missing}${detail}; it may still be building or may have failed - not installing a different version"
	fi
else
	say "resolving the latest release"
	resolve_latest
	say "the latest release is ${latest}"
	if prepare "$latest"; then
		VERSION="$latest"
		say "installing ${VERSION} for ${os}/${arch}"
	else
		latest_why="$why"
		say "${latest} is not fully published yet (${latest_why}); looking for the newest complete release"
		list_releases
		listed() { case " $release_assets " in *" $1 "*) ;; *) return 1 ;; esac; }
		parse_releases "$tmp/api.json" >"$tmp/releases"
		cloudfield_assets=no
		while read -r tag release_assets; do
			valid_tag "$tag" || continue
			# Earlier releases already carried the Android app and notices.
			for file in cloudfield-release.json cloudfield-release.json.sig $assets; do
				if listed "$file"; then cloudfield_assets=yes; break; fi
			done
			[ "$tag" != "$latest" ] || continue
			ready=yes
			for file in checksums.txt $assets; do listed "$file" || ready=no; done
			signed=no sig=no
			! listed cloudfield-release.json || signed=yes
			! listed cloudfield-release.json.sig || sig=yes
			# A fallback is always older than latest and always signed, so
			# neither a newer tag nor a 404 on every signature can pick it.
			if [ "$ready" = no ] || [ "$signed" = no ] || [ "$sig" = no ] ||
				! semver_lt "$tag" "$latest"; then
				continue
			fi
			if prepare "$tag"; then
				VERSION="$tag"
				break
			fi
			say "skipping ${tag}: not fully published (${why})"
		done <"$tmp/releases"
		if [ "$cloudfield_assets" = no ]; then
			die "The first Cloudfield stable release is being published. Try again shortly."
		fi
		[ -n "$VERSION" ] ||
			die "no complete release for ${os}/${arch} among the newest 100 releases of ${REPO}; pass --version <tag>"
		say "${latest} is not fully published yet (${latest_why}); installing ${VERSION}, the newest complete release, for ${os}/${arch}"
	fi
fi

# Every binary is staged beside its destination, on the same filesystem, so
# each replacement is a rename and a failure leaves the old install whole.
for name in $names; do
	stage="${BIN_DIR}/.${name}.install.$$"
	staged=yes
	$sudo cp "$tmp/$VERSION/${name}-${os}-${arch}" "$stage" || die "cannot write into ${BIN_DIR}"
	$sudo chmod 0755 "$stage" || die "cannot set the mode of ${stage}"
done
# The staged server publishes itself only after every question is accepted.
if [ "$vm_server" = yes ]; then
	if ! "$stage" install --help 2>&1 | grep -q '^[[:space:]]*-data-storage '; then
		die "Release ${VERSION} does not support $server_flag here, so use a release with the storage installer."
	fi
	# Releases up to v0.16.0 default to containers, and --version can pick one.
	set -- ${NO_COLOR:+env NO_COLOR=1} "$stage" install --session-runtime vm --start --data-storage "$data_storage"
	[ -z "$file_size" ] || set -- "$@" --data-file-size-gib "$file_size"
	if [ "$have_tty" = yes ]; then
		run_interactive ${sudo:+"$sudo"} "$@" >&4
	else
		$sudo "$@" </dev/null
	fi
	exit 0
fi
# The server goes first: a new CLI next to an old server is refused by it,
# while an old CLI next to a new server still updates itself.
order=""
for name in cloudfield-server cloudfield; do
	case " $names " in *" $name "*) order="${order:+$order }$name" ;; esac
done
pending="$order"
replacing=yes
for name in $order; do
	$sudo mv -f "${BIN_DIR}/.${name}.install.$$" "${BIN_DIR}/${name}" || die "cannot install ${BIN_DIR}/${name}"
	replaced="${replaced:+$replaced }${BIN_DIR}/${name}"
	pending="${pending#"$name"}"
	pending="${pending# }"
	say "installed ${BIN_DIR}/${name} ${VERSION}"
done
replacing=no staged=no

# Keep the same short names as internal/selfupdate.Link.
taken=""
for pair in cloudfield:cfd cloudfield-server:cfd-server; do
	target="${pair%%:*}" link="${BIN_DIR}/${pair#*:}"
	if [ ! -e "${BIN_DIR}/${target}" ]; then
		continue
	fi
	if [ "$target" = cloudfield ] && [ ! -e "$link" ] && [ "$(readlink "$link" 2>/dev/null)" = aether ]; then
		$sudo rm "$link"
	fi
	if [ -e "$link" ] || [ -L "$link" ]; then
		[ -L "$link" ] && [ "$link" -ef "${BIN_DIR}/${target}" ] || taken="${taken} ${pair#*:}"
		continue
	fi
	if ! ln_err="$($sudo ln -sn "$target" "$link" 2>&1)"; then
		say "warning: ${ln_err}; ${target} works as before"
	fi
done

# Use a short name only if PATH resolves it to our link.
command_name() {
	link="${BIN_DIR}/$2"
	if [ -L "$link" ] && [ "$link" -ef "${BIN_DIR}/$1" ] && [ "$(command -v "$2" 2>/dev/null)" = "$link" ]; then
		echo "$2"
		return
	fi
	echo "$1"
}
cli_name="$(command_name cloudfield cfd)"
server_name="$(command_name cloudfield-server cfd-server)"
for name in $taken; do
	typed="$cli_name"
	[ "$name" = cfd ] || typed="$server_name"
	say "${BIN_DIR}/${name} is not Cloudfield's, so it was left as it is; type ${typed}"
done

# --- finish that role's setup ------------------------------------------

setup_ran=no
setup_wrote=no
gui_built=no
gui_failure=""

# Once `cloudfield-server setup` writes the unit it ends on the commands that
# start the service, so this script must print nothing after them that
# could bury them.
run_server_setup() {
	if [ ! -x "${BIN_DIR}/cloudfield-server" ]; then
		say "the server was not installed here, so there is nothing to set up"
		return 1
	fi
	setup_sudo=""
	if [ "$(id -u)" -ne 0 ]; then
		if command -v sudo >/dev/null 2>&1; then
			setup_sudo="sudo"
		else
			say "server setup must run as root and sudo is not installed"
			return 1
		fi
	fi
	if [ "$have_tty" = no ]; then
		if [ -f "$UNIT_PATH" ]; then
			die "installed ${replaced}, but did not restart the server, because there is no terminal. Restart it onto this binary:
  ${setup_sudo:+sudo }${server_name} update --version ${VERSION}"
		fi
		die "installed ${replaced}, but did not set up the server: ${server_name} setup asks questions and there is no terminal. Set it up with flags instead:
  ${setup_sudo:+sudo }${server_name} install --session-runtime vm"
	fi
	echo
	say "running ${server_name} setup"
	: >"$tmp/setup-started"
	run_interactive $setup_sudo ${NO_COLOR:+env NO_COLOR=1} "${BIN_DIR}/cloudfield-server" setup || return 1
	# Declining setup's summary is a clean exit that writes nothing, so the
	# exit status alone cannot say whether setup printed its next steps. The
	# systemd unit can: setup rewrites it whenever it writes anything, so it
	# is not older than the marker, while a unit from an earlier install is.
	# Equal times count as written. The config file is the wrong signal,
	# because `cloudfield-server config set` creates one without a unit.
	if [ -f "$UNIT_PATH" ] && ! [ "$UNIT_PATH" -ot "$tmp/setup-started" ]; then
		setup_wrote=yes
	fi
}

# The CLI is for agents to steer Cloudfield; people should get the desktop app.
# electron-builder needs Node, and the CLI supplies it: a machine without
# Node 22+ gets a private copy downloaded into the user cache directory, so
# there is nothing to check for here.
run_gui_build() {
	if [ ! -x "${BIN_DIR}/cloudfield" ]; then
		say "the cloudfield CLI was not installed here, so there is no app to build"
		return 1
	fi
	echo
	say "building the desktop app - this downloads Electron and takes a few minutes"
	# A copy of its stdout keeps the launcher it prints for open_app. Where
	# no FIFO can be made the build runs without one and the app is not
	# opened.
	build_status=0
	if fifo_err="$(mkfifo "$tmp/gui-build.fifo" 2>&1)"; then
		tee "$tmp/gui-build.out" <"$tmp/gui-build.fifo" &
		tee_pid=$!
		run_interactive "${BIN_DIR}/cloudfield" gui build >"$tmp/gui-build.fifo" || build_status=$?
		wait "$tee_pid" || true
	else
		run_interactive "${BIN_DIR}/cloudfield" gui build || build_status=$?
	fi
	if [ "$build_status" -ne 0 ]; then
		gui_failure="\`${cli_name} gui build\` exited ${build_status}; its error is above"
		return 1
	fi
}

# Opens the app through the launcher `gui build` printed, only when a person
# at this machine's screen is running the installer as themselves. CI with a
# terminal and a virtual display is still CI.
app_opened=no
open_failure=""
open_app() {
	[ "$have_tty" = yes ] && [ -z "${CI:-}" ] &&
		[ -z "${SUDO_USER:-}${DOAS_USER:-}${PKEXEC_UID:-}" ] && [ "$(id -u)" -ne 0 ] || return 1
	case "$os" in
	linux)
		[ -n "${DISPLAY:-}${WAYLAND_DISPLAY:-}" ] || return 1
		line=launcher
		;;
	darwin)
		# Aqua is a GUI login; an SSH login is Background.
		[ "$(launchctl managername 2>/dev/null)" = Aqua ] || return 1
		# The bundle is the launcher Finder and Spotlight list.
		line=installed
		;;
	esac
	if [ ! -f "$tmp/gui-build.out" ]; then
		open_failure="\`${cli_name} gui build\` ran without its output being read: ${fifo_err:-tee did not write $tmp/gui-build.out}"
		return 1
	fi
	launcher="$(sed -n "s/^${line} //p" "$tmp/gui-build.out" | tail -n 1)"
	case "$os:$launcher" in
	linux:/*.desktop) ;;
	darwin:/*.app) set -- open "$launcher" ;;
	*)
		open_failure="\`${cli_name} gui build\` printed no launcher"
		return 1
		;;
	esac
	if [ "$os" = linux ]; then
		if command -v gio >/dev/null 2>&1; then
			set -- gio launch "$launcher"
		elif command -v gtk-launch >/dev/null 2>&1; then
			# gtk-launch takes an ID, not a file; pin the data directory
			# `gui build` wrote the entry under so no other one answers.
			id="${launcher##*/}"
			set -- env XDG_DATA_HOME="${launcher%/applications/*}" gtk-launch "${id%.desktop}"
		else
			open_failure="neither gio nor gtk-launch is installed"
			return 1
		fi
	fi
	launch="$*"
	# The app is the launcher's child. In a session of its own, with none of
	# these descriptors on the terminal, it outlives the terminal; an
	# installer that leads its session, as under `ssh -t`, would otherwise
	# take it down on exit. setsid runs in place, as its caller is not a
	# process group leader, so the launcher's exit status is the one seen.
	if [ "$os" = linux ] && command -v setsid >/dev/null 2>&1; then
		set -- setsid "$@"
	fi
	open_status=0
	"$@" </dev/null >/dev/null 2>"$tmp/open.err" 3<&- 4>&- || open_status=$?
	if [ "$open_status" -ne 0 ]; then
		open_failure="\`${launch}\` exited ${open_status}: $(cat "$tmp/open.err")"
		return 1
	fi
	app_opened=yes
}

# --- PATH, and an older CLI that would shadow this one -----------------

# The one line that adds BIN_DIR to PATH for the login shell in $SHELL.
# Nothing here edits a profile; the user runs it. SHELL is unset in
# containers, cron jobs and most CI runners - exactly the machines that take
# this branch - so an unset or unrecognised shell gets the generic export
# rather than a "parameter not set" error under `set -u`.
path_line() {
	shell_name="${SHELL:-}"
	shell_name="${shell_name##*/}"
	case "$shell_name" in
	fish) echo "fish_add_path ${BIN_DIR}   # run this one in fish" ;;
	zsh) echo "echo 'export PATH=\"${BIN_DIR}:\$PATH\"' >> ~/.zshrc" ;;
	bash)
		if [ "$os" = darwin ]; then
			echo "echo 'export PATH=\"${BIN_DIR}:\$PATH\"' >> ~/.bash_profile"
		else
			echo "echo 'export PATH=\"${BIN_DIR}:\$PATH\"' >> ~/.bashrc"
		fi
		;;
	*) echo "export PATH=\"${BIN_DIR}:\$PATH\"   # add this to your shell profile" ;;
	esac
}

check_path() {
	warned=no
	case ":${PATH}:" in
	*":${BIN_DIR}:"*) ;;
	*)
		echo
		warned=yes
		say "warning: ${BIN_DIR} is not on your PATH. Add it, then open a new shell:"
		echo "  $(path_line)"
		if [ "$BIN_DIR" = "$USER_BIN_DIR" ]; then
			say "the desktop app looks in ~/.local/bin itself, so it starts either way."
		fi
		;;
	esac

	# An older CLI in /usr/local/bin comes first on most PATHs, so it would run
	# instead of the one just installed.
	if ! [ "$BIN_DIR" -ef "$SYSTEM_BIN_DIR" ] && [ "$COMPONENTS" != server ] &&
		[ -e "${SYSTEM_BIN_DIR}/cloudfield" ]; then
		[ "$warned" = yes ] || echo
		stale="${SYSTEM_BIN_DIR}/cloudfield"
		if [ "${SYSTEM_BIN_DIR}/cfd" -ef "$stale" ]; then
			stale="${stale} ${SYSTEM_BIN_DIR}/cfd"
		fi
		say "warning: an older ${SYSTEM_BIN_DIR}/cloudfield would shadow ${BIN_DIR}/cloudfield. Remove it:"
		echo "  sudo rm -f ${stale}"
	fi
}

# The PATH warnings go before setup, which must end the run, and after the
# desktop build, whose output would bury them.
case "$ROLE" in
server)
	check_path
	run_server_setup && setup_ran=yes || true
	;;
client)
	run_gui_build && gui_built=yes || true
	if [ "${CLOUDFIELD_APP_INSTALL:-}" = 1 ]; then
		[ "$gui_built" = yes ] || die "$gui_failure"
		if open_app; then
			echo "Cloudfield installed and opened. Sign in to connect."
		else
			[ -z "$open_failure" ] || say "warning: the desktop app is installed but did not open: $open_failure"
			echo "Cloudfield installed. Open it from your applications to sign in."
		fi
		exit 0
	fi
	check_path
	[ "$gui_built" = no ] || open_app || true
	;;
*) check_path ;;
esac

# --- what happened, what is next, and the guide ------------------------

quickstart="https://github.com/${REPO}/blob/main/docs/quickstart.md"

if [ "$setup_wrote" = yes ]; then
	echo
	echo "Read the quickstart before going further: ${quickstart}"
	exit 0
fi

# step N COMMAND [NOTE] prints step N, or with N empty an alternative to the
# step above it.
step() {
	if [ $# -eq 2 ]; then
		printf '  %-3s%s%s%s\n' "$1" "$c_cmd" "$2" "$c_off"
	else
		printf '  %-3s%s%-34s%s %s# %s%s\n' "$1" "$c_cmd" "$2" "$c_off" "$c_dim" "$3" "$c_off"
	fi
}

echo
case "$ROLE" in
server)
	echo "${c_done}Done:${c_off} Cloudfield ${VERSION} is installed. This machine is your server."
	echo "Next:"
	if [ "$setup_ran" = yes ] && [ -f "$UNIT_PATH" ]; then
		# Whoever piped this to `sudo sh` is not root either, as setup decides.
		as_root=""
		if [ -n "$setup_sudo" ] || [ -n "${SUDO_USER:-}" ]; then
			as_root="sudo "
		fi
		step 1. "${as_root}systemctl daemon-reload && ${as_root}systemctl enable --now cloudfield-server"
	elif [ -f "$UNIT_PATH" ]; then
		step 1. "sudo ${server_name} update --version ${VERSION}" "restart the running server onto this binary"
	else
		step 1. "sudo ${server_name} setup" "set up the server; it prints a claim code"
	fi
	step 2. "cloudfield login" "on your computer: sign in with GitHub"
	step 3. "cloudfield link --claim <code>" "claim the server with the code setup prints"
	;;
client)
	echo "${c_done}Done:${c_off} Cloudfield ${VERSION} is installed."
	if [ "$app_opened" = yes ]; then
		echo "Cloudfield is open: connect your server there, or here:"
	elif [ "$gui_built" = yes ]; then
		echo "Open Cloudfield from your applications to connect your server, or connect here:"
	else
		echo "Connect your server:"
	fi
	step 1. "${cli_name} login" "sign in with GitHub"
	step 2. "${cli_name} link --claim <code>" "your server, with the code its setup printed"
	step "" "${cli_name} servers" "or join a server you were invited to"
	if [ "$gui_built" != yes ]; then
		step 3. "${cli_name} gui build" "the desktop app, or \`${cli_name} gui\` for a browser tab"
	fi
	;;
*)
	echo "${c_done}Done:${c_off} Cloudfield ${VERSION} is installed. Nothing else was set up on this machine."
	echo "Next:"
	n=1
	if [ "$COMPONENTS" != "client" ] && [ -f "$UNIT_PATH" ]; then
		step 1. "sudo ${server_name} update --version ${VERSION}" "on the server: restart it onto this binary"
		n=2
	elif [ "$COMPONENTS" != "client" ]; then
		step 1. "sudo ${server_name} install --session-runtime vm" "on the server: set it up"
		n=2
	fi
	step "$n." "cloudfield login" "on your computer: sign in with GitHub"
	step "$((n + 1))." "cloudfield link --claim <code>" "your server, with its claim code"
	step "" "cloudfield servers" "or join a server you were invited to"
	;;
esac
echo "Guide: ${quickstart}"
if [ -n "$gui_failure" ]; then
	echo
	say "the cloudfield CLI is installed in ${BIN_DIR}; the desktop app is not: ${gui_failure}"
fi
if [ -n "$open_failure" ]; then
	echo
	say "the desktop app is installed but did not open: ${open_failure}"
fi
