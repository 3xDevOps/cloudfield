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

# The product is named Cloudfield. Each exception below names something
# that is still called Aether: the wake prompt in a session's stored
# history, which the dashboard still has to recognise, the symbol fonts,
# two listing images not yet shot again, the edge's headers, and the old
# desktop app and CLI directory that install.md tells people to find and
# remove.
check_old_name() {
	if matches=$(git grep --untracked -n -I -w -e Aether -- "$@" |
		grep -v -E \
			-e "^web/src/store/session-rows\\.ts:[0-9]+:.*/\\^\\(\\?:Aether\\|Cloudfield\\) has" \
			-e "^web/src/index\\.css:[0-9]+:.*'Aether (Nerd )?Symbols'" \
			-e "^android/listing/README\\.md:[0-9]+:.*The Aether (mark and wordmark|board on a phone)" \
			-e "^docs/styles\\.md:[0-9]+:.*\`Aether (Nerd )?Symbols\`" \
			-e "^docs/edge\\.md:[0-9]+:.*[\`']Aether-Edge-(Version|Browser|Relay-Origin|Retiring|Regional-Relay|Regional-Pass)" \
			-e "^docs/install\\.md:[0-9]+:(.*(Programs\\\\Aether|Aether\\.(app|lnk)|Aether Desktop|app was named Aether|next start removes Aether\\.)|Aether beside Cloudfield)"); then
		printf '%s\n' "$matches"
		failed=1
	fi
}

check_old_name 'internal/edge/service/templates' 'packaging/claude-connector' \
	'packaging/chatgpt-plugin' 'android/listing' 'docs' ':(exclude)docs/plans' \
	':(exclude)docs/assets'
# Comment lines in dashboard source are not copy.
if matches=$(check_old_name 'web/src' 'web/public/sw.js' ':(exclude)web/src/test' \
	':(exclude)web/src/*.test.ts' ':(exclude)web/src/*.test.tsx' |
	grep -v -E '^[^:]+:[0-9]+:[[:space:]]*(//|/\*|\*([[:space:]]|/|$))'); then
	printf '%s\n' "$matches"
	failed=1
fi

# Strings in Go, the desktop and Android apps, scripts, images and unit
# files, and the root guides. Tests and smoke scripts hold fixtures of old
# installs. A comment line is not copy, and only a file whose language
# starts a comment with that marker drops it: Markdown keeps every line
# but <!--. A line inside a string that starts with its language's marker
# still passes, such as // in a Go raw string or # in a shell heredoc.
# Every exception is a name that has to stay, in this order:
# - Wire names only programs read: the rename plan's "What stays" lists
#   the edge's headers, two gateway headers and the SSH banner; GitHub's
#   servers are the only reader of the User-Agent.
# - Installed copies: the Windows install directory and the desktop app's
#   old name, which gui and the installers find, stop and remove.
# - The window class a window manager matches; no person reads it.
# - The mailbox extension files, copied into member homes that containers
#   of any server version share; a test pins each byte for byte.
# - The server unit's and slice's text: the rename plan's "Server unit"
#   keeps it as installed on every host, and warnIfUnitOutdated compares
#   both installed files with unit.go byte for byte (fileOutdated).
# - The edge units' Description lines and the edge image's description,
#   left on 2026-12-03 for the edge's owner to change with an edge release
#   (#1421).
# - Documentation= links and the edge image's source label, which the
#   plan's "Phase 4: the repositories" keeps under 3xDevOps/Aether.
# - Android resource identifiers only the build reads.
# - The Play feature graphic, which shows the old mark until its owner
#   replaces it; these lines say so.
if matches=$(git grep --untracked -n -I -w -e Aether -- \
	'cmd' 'internal' 'desktop' 'android/app/src/main' 'scripts' 'images' \
	'packaging/systemd' 'web/dev-server.mjs' 'Makefile' '*.md' \
	':(exclude)docs' ':(exclude)research' ':(exclude)android/listing' \
	':(exclude)*_test.go' ':(exclude)*.test.js' ':(exclude)*_test.mjs' \
	':(exclude)*-test.sh' ':(exclude)*-test.ps1' ':(exclude)scripts/*-smoke.*' \
	':(exclude)internal/selfupdate/releasetest' ':(exclude)*/testdata/*' \
	':(exclude)scripts/public-audit.sh' |
	grep -v -E \
		-e '^[^:]+\.(go|js|mjs|cjs|ts|kt):[0-9]+:[[:space:]]*(//|/\*|\*([[:space:]]|/|$))' \
		-e '^([^:]*/)?(Makefile|Dockerfile[^:/]*|config-x86_64|[^:/]+\.(sh|ps1|py|ya?ml|service|slice|timer)):[0-9]+:[[:space:]]*#' \
		-e '^[^:]+\.(xml|html|md):[0-9]+:[[:space:]]*<!--' |
	grep -v -E \
		-e "^internal/edge/proto/(api|connector|notice)\\.go:[0-9]+:.*\"Aether-Edge-[A-Za-z-]+\"\$" \
		-e "^scripts/edge-update\\.sh:[0-9]+:.*'Aether-Edge-Version: 1'" \
		-e "^(images/browser/server\\.mjs|internal/browser/client\\.go|internal/webgate/history\\.go):[0-9]+:.*\"?'?X-Aether-(Metadata|Truncated-Before)" \
		-e "^internal/(cli/dial|sshd/clientgate)\\.go:[0-9]+:.*\"SSH-2\\.0-Aether \"" \
		-e "^internal/github/github\\.go:[0-9]+:.*\"User-Agent\", \"Aether\"" \
		-e "^(cmd/aether/gui_build\\.go|internal/localops/desktop\\.go|desktop/main\\.js|scripts/install\\.ps1):[0-9]+:.*Programs(\\\\|\", \"|', ')Aether" \
		-e "^internal/localops/desktop\\.go:[0-9]+:const legacyProductName = \"Aether\"\$" \
		-e "^scripts/install\\.ps1:[0-9]+:.*@\\('Aether', 'Cloudfield' " \
		-e "^internal/localops/desktop\\.go:[0-9]+:.*\"StartupWMClass=Aether\\\\n\"\$" \
		-e "^internal/coordhooks/(omp|pi)\\.ts:[0-9]+:.*[\`']Aether mailbox: " \
		-e "^internal/coordhooks/opencode-v[12]\\.js:[0-9]+:.*Error\\('Aether(: do not co-load| mailbox wake was cancelled)" \
		-e "^(internal/serversetup/unit\\.go|packaging/systemd/aether-server\\.service):[0-9]+:Description=Aether agent development server\$" \
		-e "^(internal/serversetup/unit\\.go|packaging/systemd/aether\\.slice):[0-9]+:Description=Aether session containers\$" \
		-e "^(internal/serversetup/unit\\.go|packaging/systemd/aether-server\\.service|packaging/systemd/aether\\.slice):[0-9]+:Documentation=https://github\\.com/3xDevOps/Aether/blob/main/docs/install\\.md\$" \
		-e "^packaging/systemd/aether-edge\\.service:[0-9]+:Description=Aether edge \\(sign-in service and relay\\)\$" \
		-e "^packaging/systemd/aether-edge-update\\.service:[0-9]+:Description=Aether edge automatic update\$" \
		-e "^packaging/systemd/aether-edge-update\\.timer:[0-9]+:Description=Aether edge automatic update window\$" \
		-e "^packaging/systemd/aether-edge-update-recover\\.service:[0-9]+:Description=Aether edge: finish an update a reboot interrupted\$" \
		-e "^packaging/systemd/aether-edge\\.service:[0-9]+:Documentation=https://github\\.com/3xDevOps/Aether/blob/main/docs/edge\\.md\$" \
		-e "^packaging/systemd/(aether-edge-update\\.(service|timer)|aether-edge-update-recover\\.service):[0-9]+:Documentation=https://github\\.com/3xDevOps/Aether/blob/main/docs/edge\\.md#automatic-updates\$" \
		-e "^images/edge/Dockerfile:[0-9]+:[[:space:]]+org\\.opencontainers\\.image\\.description=\"Aether edge: GitHub sign-in and relay for Aether servers\" \\\\\$" \
		-e "^images/edge/Dockerfile:[0-9]+:[[:space:]]+org\\.opencontainers\\.image\\.source=\"https://github\\.com/3xDevOps/Aether\" \\\\\$" \
		-e "^android/app/src/main/(AndroidManifest\\.xml|res/values(-night)?/themes\\.xml):[0-9]+:.*Theme\\.Aether" \
		-e "^scripts/make-icons\\.py:[0-9]+:.*(from the Aether mark and wordmark|still shows the Aether name)" \
		-e "^CONTRIBUTING\\.md:[0-9]+:graphic still shows the Aether mark and name"); then
	printf '%s\n' "$matches"
	failed=1
fi

if [ "$failed" -ne 0 ]; then
	echo 'public audit: FAIL' >&2
	exit 1
fi

echo 'public audit: PASS'
