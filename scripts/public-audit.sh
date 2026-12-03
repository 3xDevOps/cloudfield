#!/bin/sh
set -eu

old_brand="$(printf 'Ica%s' 'rus')"
old_brand_lower="$(printf 'ica%s' 'rus')"
old_server="$(printf 'ica%s-server' 'rus')"
old_cli_path="$(printf 'cmd/%s' "$old_brand_lower")"
old_server_path="$(printf 'cmd/%s' "$old_server")"
old_unit_path="$(printf '%s.service' "$old_server")"
old_module="github.com/3xDevOps/${old_brand}"
old_operator="$(printf 'ica%s-operator' 'rus')"
plan_dir_name="$(printf 'super%s' 'powers')"
private_plan_dir="$(printf '%s/%s' 'docs' "$plan_dir_name")"
linear_host="$(printf '%s.%s/%s' 'linear' 'app' 'supersuccessfulstartup')"
private_path_one="$(printf '%s/%s' '/home' 'varram')"
private_path_two="$(printf '%s/%s' '/home' 'huang')"
issue_prefix="$(printf 'SU%s' 'P-')"
provider_prefix="$(printf '%s%s' 'sk-' 'ant-')"
provider_pattern="$(printf '%s%s' 'api' '03-')"
invite="$(printf '%s%s' '7f3c1a9e0b2d4f6a8c5e1b7d9a0f' '2c4e')"
failed=0

check_fixed() {
	needle=$1
	if matches=$(git grep --untracked -n -I -F -- "$needle" -- . ':(exclude)scripts/public-audit.sh'); then
		printf '%s\n' "$matches"
		failed=1
	fi
}

check_regex() {
	pattern=$1
	if matches=$(git grep --untracked -n -I -E -- "$pattern" -- . ':(exclude)scripts/public-audit.sh'); then
		printf '%s\n' "$matches"
		failed=1
	fi
}

check_fixed "$old_brand"
check_fixed "$old_brand_lower"
check_fixed "$old_server"
check_fixed "$old_module"
check_fixed "$old_operator"
check_fixed "$linear_host"
check_fixed "$plan_dir_name"
check_fixed "$private_path_one"
check_fixed "$private_path_two"
check_fixed '$25'
check_fixed '$150'
check_fixed '$20k'
check_fixed "$provider_prefix"
check_fixed "$provider_pattern"
check_fixed "$invite"
check_regex "${issue_prefix}[0-9]+"

legacy_path_pattern="(^|/)${private_plan_dir}(/|$)|(^|/)${old_cli_path}(/|$)|(^|/)${old_server_path}(/|$)|(^|/)${old_unit_path}$|(^|/)aether\\.db(-wal|-shm)?$|(^|/)aether-data/"
if paths=$(git ls-files --cached --others --exclude-standard | grep -E "$legacy_path_pattern"); then
	printf '%s\n' "$paths"
	failed=1
fi

# The product is named Cloudfield. Each line below excuses one name that is
# still Aether in one file, and its note says what reads it. stays excuses
# only its phrase, never another Aether on the same line; stays_line
# excuses one whole line exactly as written. Both take EREs.
stays_names=''
stays() {
	stays_names="$stays_names
\\%^$1:[0-9]+:% s%$2%@%g"
}
stays_line() {
	stays_names="$stays_names
\\%^$1:[0-9]+:$2\$%d"
}

stays 'web/src/store/session-rows\.ts' '/\^\(\?:Aether\|Cloudfield\) has' # the dashboard: wake prompts in older sessions' history
stays 'web/src/index\.css' "'Aether Symbols'" # browsers: the bundled symbol font's family
stays 'web/src/index\.css' "'Aether Nerd Symbols'" # browsers: the bundled Nerd symbol font's family
stays 'docs/styles\.md' '`Aether Symbols`' # people matching index.css: the font family
stays 'docs/styles\.md' '`Aether Nerd Symbols`' # people matching index.css: the font family
stays 'android/listing/README\.md' 'The Aether mark and wordmark' # listing editors: the feature graphic still shows it
stays 'android/listing/README\.md' 'The Aether board on a phone' # listing editors: screenshot 1 is not shot again
stays 'docs/edge\.md' "[\`']Aether-Edge-Version" # edges and servers: an edge header, rename plan "What stays"
stays 'docs/edge\.md' "[\`']Aether-Edge-Browser" # edges and servers: an edge header, rename plan "What stays"
stays 'docs/edge\.md' "[\`']Aether-Edge-Relay-Origin" # edges and servers: an edge header, rename plan "What stays"
stays 'docs/edge\.md' "[\`']Aether-Edge-Retiring" # edges and servers: an edge header, rename plan "What stays"
stays 'docs/edge\.md' "[\`']Aether-Edge-Regional-Relay" # edges and servers: an edge header, rename plan "What stays"
stays 'docs/edge\.md' "[\`']Aether-Edge-Regional-Pass" # edges and servers: an edge header, rename plan "What stays"
stays 'docs/install\.md' 'Programs\\Aether' # Windows: the CLI's install directory
stays 'docs/install\.md' 'Aether\.app' # people removing the old macOS app
stays 'docs/install\.md' 'Aether\.lnk' # people removing the old Start Menu entry
stays 'docs/install\.md' 'Aether Desktop' # people removing the old Windows app folder
stays 'docs/install\.md' 'app was named Aether' # people looking for the old app
stays 'docs/install\.md' 'next start removes Aether\.' # people looking for the old app
stays 'docs/install\.md' 'Aether beside Cloudfield' # people looking for the old app

stays 'internal/edge/proto/api\.go' '"Aether-Edge-Version"' # edges and servers: an edge header, rename plan "What stays"
stays 'internal/edge/proto/api\.go' '"Aether-Edge-Client-Addr"' # edges and servers: an edge header, rename plan "What stays"
stays 'internal/edge/proto/api\.go' '"Aether-Edge-Relay-Origin"' # edges and servers: an edge header, rename plan "What stays"
stays 'internal/edge/proto/api\.go' '"Aether-Edge-Regional-Relay"' # edges and servers: an edge header, rename plan "What stays"
stays 'internal/edge/proto/api\.go' '"Aether-Edge-Regional-Pass"' # edges and servers: an edge header, rename plan "What stays"
stays 'internal/edge/proto/connector\.go' '"Aether-Edge-Browser"' # edges and servers: an edge header, rename plan "What stays"
stays 'internal/edge/proto/notice\.go' '"Aether-Edge-Retiring"' # edges and servers: an edge header, rename plan "What stays"
stays 'scripts/edge-update\.sh' "'Aether-Edge-Version: 1'" # the relay it asks: an edge header
stays 'images/browser/server\.mjs' "'X-Aether-Metadata'" # the server's browser client reads this header
stays 'internal/browser/client\.go' '"X-Aether-Metadata"' # read from the browser image's server.mjs
stays 'internal/webgate/history\.go' '"X-Aether-Truncated-Before"' # HTTP clients of the history download
stays 'internal/cli/dial\.go' '"SSH-2\.0-Aether "' # servers of every version: the client's SSH banner
stays 'internal/sshd/clientgate\.go' '"SSH-2\.0-Aether "' # sshd: the banner of clients of every version
stays 'internal/github/github\.go' '"User-Agent", "Aether"' # GitHub's servers, and nothing else
stays 'cmd/aether/gui_build\.go' 'Programs\\Aether' # Windows: the CLI's install directory
stays 'internal/localops/desktop\.go' '"Programs", "Aether"' # Windows: the CLI's install directory
stays 'desktop/main\.js' "'Programs', 'Aether'" # Windows: the CLI's install directory
stays 'scripts/install\.ps1' 'Programs\\Aether' # Windows: the CLI's install directory
stays 'scripts/install\.ps1' "@\\('Aether', 'Cloudfield' " # the installer: removes the old desktop app's folder
stays_line 'internal/localops/desktop\.go' 'const legacyProductName = "Aether"' # gui: finds, stops and removes the old desktop app
stays 'internal/localops/desktop\.go' '"StartupWMClass=Aether\\n"' # the window manager: the app's window class
stays 'internal/coordhooks/omp\.ts' "[\`']Aether mailbox: " # every server version: a byte-pinned copy in member homes
stays 'internal/coordhooks/pi\.ts' "[\`']Aether mailbox: " # every server version: a byte-pinned copy in member homes
stays 'internal/coordhooks/opencode-v1\.js' "Error\\('Aether: do not co-load" # every server version: a byte-pinned copy in member homes
stays 'internal/coordhooks/opencode-v1\.js' "Error\\('Aether mailbox wake was cancelled" # every server version: a byte-pinned copy in member homes
stays 'internal/coordhooks/opencode-v2\.js' "Error\\('Aether: do not co-load" # every server version: a byte-pinned copy in member homes
stays 'internal/coordhooks/opencode-v2\.js' "Error\\('Aether mailbox wake was cancelled" # every server version: a byte-pinned copy in member homes
stays 'android/app/src/main/AndroidManifest\.xml' 'Theme\.Aether' # the Android build: a resource identifier
stays 'android/app/src/main/res/values/themes\.xml' 'Theme\.Aether' # the Android build: a resource identifier
stays 'android/app/src/main/res/values-night/themes\.xml' 'Theme\.Aether' # the Android build: a resource identifier
stays 'scripts/make-icons\.py' 'from the Aether mark and wordmark' # people: true until the Play graphic is replaced
stays 'scripts/make-icons\.py' 'still shows the Aether name' # people: true until the Play graphic is replaced
stays 'CONTRIBUTING\.md' 'graphic still shows the Aether mark and name' # people: true until the Play graphic is replaced

# The server compares the installed unit and slice with unit.go byte for
# byte (warnIfUnitOutdated, fileOutdated), and tests pin the packaged files
# to it; the rename plan's "Server unit" keeps that text on every host.
stays_line 'internal/serversetup/unit\.go' 'Description=Aether agent development server' # the server, against the installed unit
stays_line 'packaging/systemd/aether-server\.service' 'Description=Aether agent development server' # the server, against the installed unit
stays_line 'internal/serversetup/unit\.go' 'Description=Aether session containers' # the server, against the installed slice
stays_line 'packaging/systemd/aether\.slice' 'Description=Aether session containers' # the server, against the installed slice
stays_line 'internal/serversetup/unit\.go' 'Documentation=https://github\.com/3xDevOps/Aether/blob/main/docs/install\.md' # the server, against both installed files
stays_line 'packaging/systemd/aether-server\.service' 'Documentation=https://github\.com/3xDevOps/Aether/blob/main/docs/install\.md' # the server, against the installed unit
stays_line 'packaging/systemd/aether\.slice' 'Documentation=https://github\.com/3xDevOps/Aether/blob/main/docs/install\.md' # the server, against the installed slice
# Left on 2026-12-03 for the edge's owner to change with an edge release.
stays_line 'packaging/systemd/aether-edge\.service' 'Description=Aether edge \(sign-in service and relay\)' # systemctl on edge hosts: edge owner, #1421
stays_line 'packaging/systemd/aether-edge-update\.service' 'Description=Aether edge automatic update' # systemctl on edge hosts: edge owner, #1421
stays_line 'packaging/systemd/aether-edge-update\.timer' 'Description=Aether edge automatic update window' # systemctl on edge hosts: edge owner, #1421
stays_line 'packaging/systemd/aether-edge-update-recover\.service' 'Description=Aether edge: finish an update a reboot interrupted' # systemctl on edge hosts: edge owner, #1421
stays_line 'images/edge/Dockerfile' '[[:space:]]+org\.opencontainers\.image\.description="Aether edge: GitHub sign-in and relay for Aether servers" \\' # docker inspect: edge owner, #1421
# GitHub redirects these; the rename plan's "Phase 4: the repositories"
# keeps them under 3xDevOps/Aether.
stays_line 'packaging/systemd/aether-edge\.service' 'Documentation=https://github\.com/3xDevOps/Aether/blob/main/docs/edge\.md' # systemctl, then GitHub's redirect
stays_line 'packaging/systemd/aether-edge-update\.service' 'Documentation=https://github\.com/3xDevOps/Aether/blob/main/docs/edge\.md#automatic-updates' # systemctl, then GitHub's redirect
stays_line 'packaging/systemd/aether-edge-update\.timer' 'Documentation=https://github\.com/3xDevOps/Aether/blob/main/docs/edge\.md#automatic-updates' # systemctl, then GitHub's redirect
stays_line 'packaging/systemd/aether-edge-update-recover\.service' 'Documentation=https://github\.com/3xDevOps/Aether/blob/main/docs/edge\.md#automatic-updates' # systemctl, then GitHub's redirect
stays_line 'images/edge/Dockerfile' '[[:space:]]+org\.opencontainers\.image\.source="https://github\.com/3xDevOps/Aether" \\' # registries, then GitHub's redirect

# Prints each git grep line on stdin whose text still holds the name Aether
# once every excepted name in its file is replaced by @. The name stands
# alone when no letter, digit or underscore touches it, when underscores
# that touch it lead to the line's edge or another character (Markdown's
# _Aether_), or when a string escape such as \n, \x1b, —, \033 or
# PowerShell's `n comes right before it. An identifier such as AetherDesktop
# or X_Aether_Y is not the name.
old_name_left() {
	sed -n -E -e h -e "$stays_names" -e 's/^[^:]*:[0-9]+://' \
		-e '/((^|[^A-Za-z0-9_])_*|(\\|`)[A-Za-z]|\\(x[0-9A-Fa-f]{2}|u[0-9A-Fa-f]{4}|[0-7]{1,3}))Aether_*([^A-Za-z0-9_]|$)/!d' \
		-e g -e p
}

check_old_name() {
	matches=$(git grep --untracked -n -I -e Aether -- "$@" | old_name_left)
	if [ -n "$matches" ]; then
		printf '%s\n' "$matches"
		failed=1
	fi
}

check_old_name 'internal/edge/service/templates' 'packaging/claude-connector' \
	'packaging/chatgpt-plugin' 'android/listing' 'docs' ':(exclude)docs/plans'
# Comment lines in dashboard source are not copy.
if matches=$(check_old_name 'web/src' 'web/public/sw.js' ':(exclude)web/src/test' \
	':(exclude)web/src/*.test.ts' ':(exclude)web/src/*.test.tsx' |
	grep -v -E '^[^:]+:[0-9]+:[[:space:]]*(//|/\*|\*([[:space:]]|/|$))'); then
	printf '%s\n' "$matches"
	failed=1
fi

# Strings in Go, the desktop and Android apps, scripts, images and unit
# files, and the root guides. Tests, smoke checks and the mocks, fakes and
# helpers only tests build hold fixtures of old installs. A comment line is
# not copy, and only a file whose language starts a comment with that
# marker drops it: Markdown keeps every line but <!--. A line inside a
# string that starts with its language's marker still passes, such as //
# in a Go raw string or # in a shell heredoc.
matches=$(git grep --untracked -n -I -e Aether -- \
	'cmd' 'internal' 'desktop' 'android/app/src/main' 'scripts' 'images' \
	'packaging/systemd' 'web/dev-server.mjs' 'Makefile' '*.md' \
	':(exclude)docs' ':(exclude)research' ':(exclude)android/listing' \
	':(exclude)*_test.go' ':(exclude)*.test.js' ':(exclude)*.test.mjs' \
	':(exclude)*_test.mjs' ':(exclude)*-test.sh' ':(exclude)*-test.ps1' \
	':(exclude)scripts/*-smoke.*' ':(exclude)scripts/update-smoke-app.cjs' \
	':(exclude)images/browser/smoke.mjs' ':(exclude)images/smoke' \
	':(exclude)*/testdata/*' ':(exclude)internal/selfupdate/releasetest' \
	':(exclude)internal/acphost/acpmock' ':(exclude)internal/codexapp/codexmock' \
	':(exclude)internal/assistant/eval/fake.go' ':(exclude)internal/sessioneval/fake.go' \
	':(exclude)internal/store/storetest' ':(exclude)internal/edge/edgetest' \
	':(exclude)internal/testhome' ':(exclude)scripts/public-audit.sh' |
	grep -v -E \
		-e '^[^:]+\.(go|js|mjs|cjs|ts|kt):[0-9]+:[[:space:]]*(//|/\*|\*([[:space:]]|/|$))' \
		-e '^([^:]*/)?(Makefile|Dockerfile|Dockerfile\.dockerignore|config-x86_64|[^:/]+\.(sh|ps1|py|ya?ml|service|slice|timer)):[0-9]+:[[:space:]]*#' \
		-e '^[^:]+\.(xml|html|md):[0-9]+:[[:space:]]*<!--' |
	old_name_left)
if [ -n "$matches" ]; then
	printf '%s\n' "$matches"
	failed=1
fi

if [ "$failed" -ne 0 ]; then
	echo 'public audit: FAIL' >&2
	exit 1
fi

echo 'public audit: PASS'
